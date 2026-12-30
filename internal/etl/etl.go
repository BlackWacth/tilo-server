// 构建期 ETL：把 word-atlas.json 导入 SQLite（words / sentences / lemma_index / lessons），
// 并打包内容包（content.db + manifest.json + 可选 pron.zip）。
// 非服务：幂等可重跑，仅重建内容表，不影响 users / refresh_tokens。
// 用法：go run ./internal/etl -source data/word-atlas.json -db data/tilo.db -with-audio
package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/BlackWacth/tilo-server/internal/store"
)

func main() {
	source := flag.String("source", "data/word-atlas.json", "word-atlas.json 路径")
	dbPath := flag.String("db", "data/tilo.db", "SQLite 数据库路径")
	withAudio := flag.Bool("with-audio", false, "接入 data/audio/{uk,us} 生成 manifest 与 pron.zip")
	contentDir := flag.String("content-dir", "data/content", "内容包输出目录")
	lessonSize := flag.Int("lesson-size", 10, "每课句数")
	flag.Parse()

	raw, err := os.ReadFile(*source)
	if err != nil {
		log.Fatalf("read source: %v", err)
	}
	var words []atlasWord
	if err := json.Unmarshal(raw, &words); err != nil {
		log.Fatalf("parse json: %v", err)
	}
	log.Printf("parsed %d words from %s", len(words), *source)

	db, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := rebuild(db, words, *lessonSize); err != nil {
		log.Fatalf("etl: %v", err)
	}
	// M3：内容包（content.db + manifest + 可选 pron.zip）；无音频目录时仍产出数据包
	// 音频目录约定 data/audio/{uk,us}（与 scripts/fetch-audio.sh 输出一致）
	audioDir := filepath.Join(filepath.Dir(*dbPath), "audio")
	if err := Package(*dbPath, *contentDir, audioDir, *withAudio); err != nil {
		log.Fatalf("pack: %v", err)
	}
}

func rebuild(db *sql.DB, words []atlasWord, lessonSize int) error {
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
