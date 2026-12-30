package main

import (
	"database/sql"
	"fmt"
	"strings"
)

// buildLessons M3 课程规划：按 (cefr, topic) 分组、组内句长升序（由易到难）、
// 每课固定 lessonSize 句；order_idx 同 cefr 内按 topic 字母序连续编号。
// 在内容表重建的同一事务内执行，原子提交，可重跑（先清 lessons、重置句子映射）。
func buildLessons(tx *sql.Tx, lessonSize int) error {
	if _, err := tx.Exec(`DELETE FROM lessons`); err != nil {
		return fmt.Errorf("clear lessons: %w", err)
	}
	if _, err := tx.Exec(`UPDATE sentences SET lesson_id = NULL, lesson_order = 0`); err != nil {
		return fmt.Errorf("reset lesson refs: %w", err)
	}

	// 先物化句子元数据再写库，避免同一事务内 SELECT 游标未关闭时交错 UPDATE。
	type sent struct {
		id          int64
		cefr, topic string
	}
	rows, err := tx.Query(`SELECT id, cefr, topic FROM sentences ORDER BY cefr, topic, len_words, id`)
	if err != nil {
		return err
	}
	var all []sent
	for rows.Next() {
		var s sent
		if err := rows.Scan(&s.id, &s.cefr, &s.topic); err != nil {
			rows.Close()
			return err
		}
		all = append(all, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	insLesson, err := tx.Prepare(`INSERT INTO lessons
		(code, title, cefr, topic, order_idx, sentence_count)
		VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insLesson.Close()
	updSentence, err := tx.Prepare(`UPDATE sentences SET lesson_id = ?, lesson_order = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer updSentence.Close()

	var curCefr, curTopic string
	var orderIdx, seqInTopic int // order_idx：cefr 内第几课；seqInTopic：topic 内第几课
	var lessonID int64
	var batch []int64

	flush := func() error {
		for i, sid := range batch {
			if _, err := updSentence.Exec(lessonID, i+1, sid); err != nil {
				return err
			}
		}
		batch = batch[:0]
		return nil
	}
	startLesson := func() error {
		orderIdx++
		seqInTopic++
		code := fmt.Sprintf("%s-%s-%02d", curCefr, curTopic, seqInTopic)
		title := fmt.Sprintf("%s · %s · %02d", curTopic, strings.ToUpper(curCefr), seqInTopic)
		res, err := insLesson.Exec(code, title, curCefr, curTopic, orderIdx, lessonSize)
		if err != nil {
			return fmt.Errorf("insert lesson %s: %w", code, err)
		}
		lessonID, err = res.LastInsertId()
		return err
	}

	for _, s := range all {
		// 缺 cefr/topic 的句子不编课（保持未分配，lesson_id 为 NULL）
		if s.cefr == "" || s.topic == "" {
			continue
		}
		if s.cefr != curCefr || s.topic != curTopic {
			if err := flush(); err != nil {
				return err
			}
			if s.cefr != curCefr {
				curCefr = s.cefr
				orderIdx = 0
			}
			if s.topic != curTopic {
				curTopic = s.topic
				seqInTopic = 0
			}
			if err := startLesson(); err != nil {
				return err
			}
		} else if len(batch) >= lessonSize {
			if err := flush(); err != nil {
				return err
			}
			if err := startLesson(); err != nil {
				return err
			}
		}
		batch = append(batch, s.id)
	}
	if err := flush(); err != nil {
		return err
	}

	// 末课可能不满 lessonSize，按实际句数回填
	if _, err := tx.Exec(`UPDATE lessons SET sentence_count =
		(SELECT COUNT(*) FROM sentences s WHERE s.lesson_id = lessons.id)`); err != nil {
		return fmt.Errorf("fill sentence_count: %w", err)
	}
	return nil
}
