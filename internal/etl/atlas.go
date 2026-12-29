package main

// atlasWord 对应 word-atlas.json 的词条结构（数据源见 scripts/fetch-atlas.sh）。
type atlasSense struct {
	Pos string `json:"pos"`
	Zh  string `json:"zh"`
	En  string `json:"en"`
}

type atlasExample struct {
	En string `json:"en"`
	Zh string `json:"zh"`
}

type atlasWord struct {
	W      string         `json:"w"`
	UK     string         `json:"uk"`
	US     string         `json:"us"`
	Senses []atlasSense   `json:"senses"`
	Ex     []atlasExample `json:"ex"`
	Col    []string       `json:"col"`
	Fam    []string       `json:"fam"`
	Syn    []string       `json:"syn"`
	Ant    []string       `json:"ant"`
	Tip    string         `json:"tip"`
	Cefr   string         `json:"cefr"`
	Topic  string         `json:"topic"`
	ID     string         `json:"id"`
}
