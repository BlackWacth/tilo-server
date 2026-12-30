package main

import (
	"slices"
	"strings"
)

// irregularForms 原形 → 不规则变形（全小写）；ETL 反向展开为 surface → 原形索引。
// 只收高频词；命中与否都经词表校验，未收录的变形自然落到未覆盖统计。
var irregularForms = map[string][]string{
	"be":         {"was", "were", "been", "being", "am", "is", "are"},
	"have":       {"has", "had", "having"},
	"do":         {"does", "did", "done", "doing"},
	"go":         {"went", "gone", "goes", "going"},
	"say":        {"said", "says", "saying"},
	"get":        {"got", "gotten", "gets", "getting"},
	"make":       {"made", "makes", "making"},
	"know":       {"knew", "known", "knows", "knowing"},
	"think":      {"thought", "thinks", "thinking"},
	"take":       {"took", "taken", "takes", "taking"},
	"see":        {"saw", "seen", "sees", "seeing"},
	"come":       {"came", "comes", "coming"},
	"give":       {"gave", "given", "gives", "giving"},
	"find":       {"found", "finds", "finding"},
	"tell":       {"told", "tells", "telling"},
	"feel":       {"felt", "feels", "feeling"},
	"leave":      {"left", "leaves", "leaving"},
	"keep":       {"kept", "keeps", "keeping"},
	"begin":      {"began", "begun", "begins", "beginning"},
	"show":       {"showed", "shown", "shows", "showing"},
	"hear":       {"heard", "hears", "hearing"},
	"run":        {"ran", "runs", "running"},
	"hold":       {"held", "holds", "holding"},
	"bring":      {"brought", "brings", "bringing"},
	"write":      {"wrote", "written", "writes", "writing"},
	"sit":        {"sat", "sits", "sitting"},
	"stand":      {"stood", "stands", "standing"},
	"lose":       {"lost", "loses", "losing"},
	"pay":        {"paid", "pays", "paying"},
	"meet":       {"met", "meets", "meeting"},
	"learn":      {"learnt", "learns", "learning"},
	"lead":       {"led", "leads", "leading"},
	"understand": {"understood", "understands", "understanding"},
	"speak":      {"spoke", "spoken", "speaks", "speaking"},
	"break":      {"broke", "broken", "breaks", "breaking"},
	"teach":      {"taught", "teaches", "teaching"},
	"wear":       {"wore", "worn", "wears", "wearing"},
	"buy":        {"bought", "buys", "buying"},
	"catch":      {"caught", "catches", "catching"},
	"choose":     {"chose", "chosen", "chooses", "choosing"},
	"drive":      {"drove", "driven", "drives", "driving"},
	"eat":        {"ate", "eaten", "eats", "eating"},
	"fall":       {"fell", "fallen", "falls", "falling"},
	"feed":       {"fed", "feeds", "feeding"},
	"fly":        {"flew", "flown", "flies", "flying"},
	"forget":     {"forgot", "forgotten", "forgets", "forgetting"},
	"grow":       {"grew", "grown", "grows", "growing"},
	"hide":       {"hid", "hidden", "hides", "hiding"},
	"build":      {"built", "builds", "building"},
	"send":       {"sent", "sends", "sending"},
	"sleep":      {"slept", "sleeps", "sleeping"},
	"spend":      {"spent", "spends", "spending"},
	"sell":       {"sold", "sells", "selling"},
	"win":        {"won", "wins", "winning"},
	"rise":       {"rose", "risen", "rises", "rising"},
	"draw":       {"drew", "drawn", "draws", "drawing"},
	"ride":       {"rode", "ridden", "rides", "riding"},
	"shake":      {"shook", "shaken", "shakes", "shaking"},
	"sing":       {"sang", "sung", "sings", "singing"},
	"swim":       {"swam", "swum", "swims", "swimming"},
	"throw":      {"threw", "thrown", "throws", "throwing"},
	"wake":       {"woke", "woken", "wakes", "waking"},
	"mean":       {"meant", "means", "meaning"},
	"become":     {"became", "becomes", "becoming"},
	"child":      {"children"},
	"man":        {"men"},
	"woman":      {"women"},
	"person":     {"people"},
	"tooth":      {"teeth"},
	"foot":       {"feet"},
	"mouse":      {"mice"},
}

// irregularReverse 变形 → 原形（首见优先）。
var irregularReverse = func() map[string]string {
	m := make(map[string]string, 256)
	for lemma, forms := range irregularForms {
		for _, f := range forms {
			if _, exists := m[f]; !exists {
				m[f] = lemma
			}
		}
	}
	return m
}()

// ruleLemmas 按后缀规则给出候选原形；候选必须再对照词表验证，错误的会被丢弃。
func ruleLemmas(tok string) []string {
	var out []string
	add := func(s string) {
		if s != "" && s != tok && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	// 名词复数
	if strings.HasSuffix(tok, "ies") && len(tok) > 4 {
		add(tok[:len(tok)-3] + "y") // studies→study
	}
	if strings.HasSuffix(tok, "ves") && len(tok) > 4 {
		add(tok[:len(tok)-3] + "f")  // leaves→leaf
		add(tok[:len(tok)-3] + "fe") // knives→knife
	}
	if strings.HasSuffix(tok, "es") && len(tok) > 3 {
		add(tok[:len(tok)-2]) // boxes→box, watches→watch, goes→go
	}
	if strings.HasSuffix(tok, "s") && len(tok) > 2 && !strings.HasSuffix(tok, "ss") {
		add(tok[:len(tok)-1]) // books→book, makes→make
	}
	// 动词 -ing：making→make, stopping→stop, reading→read
	if strings.HasSuffix(tok, "ing") && len(tok) > 5 {
		b := tok[:len(tok)-3]
		add(b)
		add(b + "e")
		if len(b) >= 2 && b[len(b)-1] == b[len(b)-2] {
			add(b[:len(b)-1]) // 双写辅音：stopping→stopp→stop
		}
	}
	// 动词 -ed：worked→work, hoped→hope, stopped→stop
	if strings.HasSuffix(tok, "ed") && len(tok) > 4 {
		b := tok[:len(tok)-2]
		add(b)
		add(b + "e")
		if len(b) >= 2 && b[len(b)-1] == b[len(b)-2] {
			add(b[:len(b)-1])
		}
	}
	return out
}
