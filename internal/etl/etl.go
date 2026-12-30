// Package etl 内容 ETL：把 word-atlas.json 导入 SQLite（words / sentences / lemma_index / lessons），
// 并打包内容包（content.db + manifest.json + 可选 pron.zip）。
// 幂等可重跑，仅重建内容表，不影响 users / refresh_tokens / progress。
// 既作为构建期 CLI（cmd/etl），也被服务端内置的内容自动更新流水线（internal/updater）调用。
package etl

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/BlackWacth/tilo-server/internal/store"
)

// Options 构建选项。
type Options struct {
	LessonSize int  // 每课句数，<=0 默认 10
	WithAudio  bool // 接入 audio/{uk,us} 生成 manifest 与 pron.zip
}

// Result 一次完整构建（重建 + 打包）的结果。
type Result struct {
	Words     int
	Sentences int
	Lessons   int
	Pack      PackResult
}

// LoadAtlas 读取并解析 word-atlas.json。
func LoadAtlas(path string) ([]atlasWord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read source: %w", err)
	}
	var words []atlasWord
	if err := json.Unmarshal(raw, &words); err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	if len(words) == 0 {
		return nil, errors.New("word-atlas.json 为空")
	}
	return words, nil
}

// Run 完整构建：读 word-atlas.json → 重建 db 内容表 → 打包 contentDir。
// 音频目录固定为 <db 所在目录>/audio/{uk,us}（与 scripts/fetch-audio.sh 一致）。
func Run(dbPath, sourcePath, contentDir string, opts Options) (Result, error) {
	if opts.LessonSize <= 0 {
		opts.LessonSize = 10
	}
	words, err := LoadAtlas(sourcePath)
	if err != nil {
		return Result{}, err
	}
	log.Printf("etl: parsed %d words from %s", len(words), sourcePath)

	db, err := store.Open(dbPath)
	if err != nil {
		return Result{}, fmt.Errorf("open db: %w", err)
	}
	if err := Rebuild(db, words, opts.LessonSize); err != nil {
		db.Close()
		return Result{}, fmt.Errorf("etl: %w", err)
	}
	var res Result
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM words),
		(SELECT COUNT(*) FROM sentences),
		(SELECT COUNT(*) FROM lessons)`).Scan(&res.Words, &res.Sentences, &res.Lessons); err != nil {
		db.Close()
		return Result{}, fmt.Errorf("count: %w", err)
	}
	if err := db.Close(); err != nil {
		return Result{}, fmt.Errorf("close db: %w", err)
	}
	audioDir := filepath.Join(filepath.Dir(dbPath), "audio")
	if _, err := os.Stat(audioDir); errors.Is(err, fs.ErrNotExist) {
		audioDir = "" // 无音频目录：只出数据包，不阻塞
	}
	pack, err := Package(dbPath, contentDir, audioDir, opts.WithAudio)
	if err != nil {
		return Result{}, fmt.Errorf("pack: %w", err)
	}
	res.Pack = pack
	return res, nil
}

func Rebuild(db *sql.DB, words []atlasWord, lessonSize int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 内容表整体重建；先删子表再删 words（外键开启）。
	for _, stmt := range []string{
		`DELETE FROM lemma_index`,
		`DELETE FROM sentences`,
		`DELETE FROM words`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("clear content tables: %w", err)
		}
	}
	// 重置自增计数：sentences/lessons 的 id 必须每次重建一致（id 对外暴露为
	// 句子游标与课内主键，漂移会让内容包 sha256/version 每次重跑都变）
	var hasSeq int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'`).Scan(&hasSeq); err != nil {
		return fmt.Errorf("check sqlite_sequence: %w", err)
	}
	if hasSeq > 0 {
		if _, err := tx.Exec(`DELETE FROM sqlite_sequence WHERE name IN ('sentences','lessons')`); err != nil {
			return fmt.Errorf("reset sqlite_sequence: %w", err)
		}
	}

	insWord, err := tx.Prepare(`INSERT INTO words
		(id, w, uk_ipa, us_ipa, senses_json, collocations_json, family_json, tip, cefr, topic)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insWord.Close()

	insSentence, err := tx.Prepare(`INSERT OR IGNORE INTO sentences
		(en, zh, source_word_id, cefr, topic, len_words, audio_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insSentence.Close()

	// 词典与 lemma 映射先在内存里完整收集，最后统一刷库：
	// 1) 词典必须先建全，否则处理例句时会把排在列表后面的词误判为未覆盖；
	// 2) SQLite 外键是立即检查，lemma_index 若边扫边插，指向尚未入库词条的
	//    变形（如 children 出现在 child 入库之前）会触发 FOREIGN KEY 失败。
	dict := make(map[string]bool, len(words))
	for _, aw := range words {
		dict[wordID(aw)] = true
	}
	lemmas := make(map[string]string, 4096)
	var totalTok, direct, viaRule, stopTok, uncovered int
	uncCount := map[string]int{}

	// 第一遍：words + sentences + lemma 映射（词表种子 = 词条原形）
	for _, aw := range words {
		id := wordID(aw)
		cefr := strings.ToLower(strings.TrimSpace(aw.Cefr))

		sensesJSON, err := json.Marshal(aw.Senses)
		if err != nil {
			return err
		}
		colJSON, err := json.Marshal(aw.Col)
		if err != nil {
			return err
		}
		famJSON, err := json.Marshal(aw.Fam)
		if err != nil {
			return err
		}
		if _, err := insWord.Exec(id, aw.W, aw.UK, aw.US,
			string(sensesJSON), string(colJSON), string(famJSON),
			aw.Tip, cefr, aw.Topic); err != nil {
			return fmt.Errorf("insert word %s: %w", id, err)
		}

		for _, ex := range aw.Ex {
			toks := tokenize(ex.En)
			// 例句音频转端侧 TTS（M3 v0.3）：audio_ref 字段保留（M2 契约兼容），值恒为空串
			if _, err := insSentence.Exec(ex.En, ex.Zh, id, cefr, aw.Topic,
				len(toks), ""); err != nil {
				if !store.IsUniqueViolation(err) { // 同句出现在多个词的例句里，保留首见
					return fmt.Errorf("insert sentence for %s: %w", id, err)
				}
			}
			for _, tok := range toks {
				totalTok++
				if dict[tok] {
					direct++ // 精确命中：词表原形即被索引（identity 不入 lemma_index，lookup 先查 words）
					continue
				}
				if lem := irregularReverse[tok]; lem != "" && dict[lem] {
					viaRule++
					lemmas[tok] = lem
					continue
				}
				matched := false
				for _, cand := range ruleLemmas(tok) {
					if dict[cand] {
						viaRule++
						lemmas[tok] = cand
						matched = true
						break
					}
				}
				if !matched {
					if stopwords[tok] {
						stopTok++
					} else {
						uncovered++
						uncCount[tok]++
					}
				}
			}
		}
	}

	// 第二遍：fam 派生词索引（librarian (n.) → library），仅收录不在词表内的词形
	for _, aw := range words {
		id := wordID(aw)
		for _, f := range aw.Fam {
			fields := strings.Fields(f)
			if len(fields) == 0 {
				continue
			}
			surface := strings.ToLower(strings.Trim(fields[0], ".,()"))
			if surface == "" || surface == id || dict[surface] {
				continue
			}
			lemmas[surface] = id
		}
	}

	// 全部 words 已入库，统一刷 lemma_index（外键此时全部满足）。
	insLemma, err := tx.Prepare(`INSERT OR REPLACE INTO lemma_index (surface, word_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer insLemma.Close()
	// map 遍历无序，排序后再插：否则 lemma_index 行序随机，content.db 字节级不可复现
	surfaces := make([]string, 0, len(lemmas))
	for surface := range lemmas {
		surfaces = append(surfaces, surface)
	}
	sort.Strings(surfaces)
	for _, surface := range surfaces {
		if _, err := insLemma.Exec(surface, lemmas[surface]); err != nil {
			return fmt.Errorf("insert lemma %s: %w", surface, err)
		}
	}

	// M3：课程规划（与内容表重建同一事务，原子提交）
	if err := buildLessons(tx, lessonSize); err != nil {
		return fmt.Errorf("build lessons: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	report(totalTok, direct, viaRule, stopTok, uncovered, uncCount)
	return nil
}

func wordID(aw atlasWord) string {
	if aw.ID != "" {
		return aw.ID
	}
	return strings.ToLower(aw.W)
}

// tokenize 按空白/标点/符号切分并小写归一。
func tokenize(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, strings.ToLower(f))
	}
	return out
}

// report 打印覆盖率报告：≥90%（content-coverage）为设计验收目标。
func report(total, direct, rule, stop, uncovered int, uncCount map[string]int) {
	content := direct + rule + uncovered
	var cov float64
	if content > 0 {
		cov = float64(direct+rule) / float64(content) * 100
	}
	log.Printf("tokens total=%d dict=%d rule=%d stopword=%d uncovered=%d content-coverage=%.1f%%",
		total, direct, rule, stop, uncovered, cov)

	type kv struct {
		k string
		v int
	}
	var tops []kv
	for k, v := range uncCount {
		tops = append(tops, kv{k, v})
	}
	sort.Slice(tops, func(i, j int) bool { return tops[i].v > tops[j].v })
	if len(tops) > 50 {
		tops = tops[:50]
	}
	if len(tops) > 0 {
		parts := make([]string, 0, len(tops))
		for _, t := range tops {
			parts = append(parts, fmt.Sprintf("%s(%d)", t.k, t.v))
		}
		log.Printf("top uncovered: %s", strings.Join(parts, ", "))
	}
}
