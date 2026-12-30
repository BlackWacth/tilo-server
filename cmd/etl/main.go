// 构建期 ETL CLI：把 word-atlas.json 导入 SQLite 并打包内容包。
// 与服务端内置内容更新流水线共用 internal/etl；也可用 `tilo-server etl` 子命令替代。
// 用法：go run ./cmd/etl -source data/word-atlas.json -db data/tilo.db -with-audio
package main

import (
	"flag"
	"log"

	"github.com/BlackWacth/tilo-server/internal/etl"
)

func main() {
	source := flag.String("source", "data/word-atlas.json", "word-atlas.json 路径")
	dbPath := flag.String("db", "data/tilo.db", "SQLite 数据库路径（音频目录取同目录 audio/）")
	withAudio := flag.Bool("with-audio", false, "接入 data/audio/{uk,us} 生成 manifest 与 pron.zip")
	contentDir := flag.String("content-dir", "data/content", "内容包输出目录")
	lessonSize := flag.Int("lesson-size", 10, "每课句数")
	flag.Parse()

	res, err := etl.Run(*dbPath, *source, *contentDir, etl.Options{LessonSize: *lessonSize, WithAudio: *withAudio})
	if err != nil {
		log.Fatalf("etl: %v", err)
	}
	log.Printf("etl: words=%d sentences=%d lessons=%d version=%s db=%d bytes audio=%d files packs=%d",
		res.Words, res.Sentences, res.Lessons, res.Pack.Version, res.Pack.DBSize, res.Pack.AudioFiles, res.Pack.Packs)
}
