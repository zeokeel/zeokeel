package mcpserver

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Tokenizer 把文本切分为检索词。默认实现对中文取单字与相邻二字，对字母数字取整词；
// cmd/zeokeel 可以注入基于中文分词的实现（规格第 10.9.1 节：按中文分词后的 BM25 排序）。
type Tokenizer func(text string) []string

func defaultTokenize(text string) []string {
	var out []string
	var word []rune
	var han []rune
	flushWord := func() {
		if len(word) > 0 {
			out = append(out, string(word))
			word = word[:0]
		}
	}
	flushHan := func() {
		for i, r := range han {
			out = append(out, string(r))
			if i+1 < len(han) {
				out = append(out, string(han[i:i+2]))
			}
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

// Analyzer 区分索引分词与查询分词；*search.Segmenter（gse，第 13.2.1 节）满足该接口。
type Analyzer interface {
	IndexTokens(text string) []string
	QueryTokens(text string) []string
}

// tokenizerAnalyzer 把单个 Tokenizer 同时用于索引与查询。
type tokenizerAnalyzer struct{ t Tokenizer }

func (a tokenizerAnalyzer) IndexTokens(text string) []string { return a.t(text) }
func (a tokenizerAnalyzer) QueryTokens(text string) []string { return a.t(text) }

type searchDoc struct {
	key  string
	text string
}

// searchIndex 是一个小型 BM25 索引（每个请求按可见能力构建，规模为几十到几百个文档）。
type searchIndex struct {
	analyzer Analyzer
	keys     []string
	tf       []map[string]int
	lens     []int
	df       map[string]int
	avgLen   float64
}

func newSearchIndex(docs []searchDoc, analyzer Analyzer) *searchIndex {
	sorted := append([]searchDoc(nil), docs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].key < sorted[j].key })
	idx := &searchIndex{analyzer: analyzer, df: map[string]int{}}
	total := 0
	for _, d := range sorted {
		toks := analyzer.IndexTokens(d.text)
		tf := map[string]int{}
		for _, t := range toks {
			tf[t]++
		}
		for t := range tf {
			idx.df[t]++
		}
		idx.keys = append(idx.keys, d.key)
		idx.tf = append(idx.tf, tf)
		idx.lens = append(idx.lens, len(toks))
		total += len(toks)
	}
	if len(sorted) > 0 {
		idx.avgLen = float64(total) / float64(len(sorted))
	}
	return idx
}

// search 返回按 BM25 得分降序的文档键（得分为 0 的不返回）；空查询按键名顺序返回。
func (idx *searchIndex) search(query string, limit int) []string {
	terms := idx.analyzer.QueryTokens(query)
	if len(terms) == 0 {
		return append([]string(nil), idx.keys[:min(limit, len(idx.keys))]...)
	}
	const k1, b = 1.2, 0.75
	n := float64(len(idx.keys))
	type scored struct {
		i     int
		score float64
	}
	var res []scored
	for i, tf := range idx.tf {
		s := 0.0
		for _, t := range terms {
			f := float64(tf[t])
			if f == 0 {
				continue
			}
			df := float64(idx.df[t])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			s += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(idx.lens[i])/idx.avgLen))
		}
		if s > 0 {
			res = append(res, scored{i, s})
		}
	}
	sort.SliceStable(res, func(a, c int) bool { return res[a].score > res[c].score })
	out := make([]string, 0, min(limit, len(res)))
	for _, r := range res[:min(limit, len(res))] {
		out = append(out, idx.keys[r.i])
	}
	return out
}
