package main

// stopwords 功能词表：冠词/代词/助动词/介词/连词等。
// 句中出现时不参与 lemma 索引、不计入未覆盖；点词查询由客户端内置虚词词典兜底（PRD 既定方案）。
// 注意：ETL 里词表命中优先于本表，词表内的实词（如 will/need）不受影响。
var stopwords = map[string]bool{}

func init() {
	for _, w := range []string{
		// 冠词/连词/介词
		"the", "a", "an", "and", "or", "but", "if", "then", "than", "so",
		"because", "as", "of", "to", "in", "on", "at", "by", "for", "with",
		"from", "into", "onto", "about", "above", "after", "before", "below",
		"between", "during", "through", "under", "over", "until", "up", "down",
		"out", "off", "again", "further", "once", "here", "there", "when",
		"where", "why", "how", "near", "since", "against", "among", "around",
		"behind", "despite", "except", "inside", "outside", "toward", "towards",
		"upon", "within", "without", "along", "across", "beyond", "per",
		// 代词/限定词
		"i", "me", "my", "we", "us", "our", "you", "your", "he", "him", "his",
		"she", "her", "it", "its", "they", "them", "their", "this", "that",
		"these", "those", "who", "whom", "whose", "which", "what", "all",
		"any", "both", "each", "more", "most", "other", "some", "such", "no",
		"nor", "not", "only", "same", "too", "very", "own",
		// 助动词/情态动词
		"is", "are", "was", "were", "am", "be", "been", "being",
		"have", "has", "had", "having", "will", "would", "can", "could",
		"shall", "should", "may", "might", "must",
		// 缩写残片（it's → it + s 等）
		"s", "t", "ll", "re", "ve", "d", "m",
	} {
		stopwords[w] = true
	}
}
