package search

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/go-ego/gse"
)

// customWordFreq 是企业自定义词的词频（足够高，使其优先成词）。
const customWordFreq = 100_000

// MaxCustomWordRunes 是单个自定义词的最大字符数（第 13.2.1 节）。
const MaxCustomWordRunes = 32

// Segmenter 是应用层中文分词（第 13.2.1 节）：go-ego/gse 以 -tags ne 构建（不内嵌 gse 自带词典），
// 只加载随平台分发的 jieba dict.txt（MIT）与自定义词（企业词典 + 业务词，ADR-057）。可并发使用。
type Segmenter struct {
	mu    sync.RWMutex
	seg   *gse.Segmenter
	words map[string]bool // 当前加入的自定义词（不含 jieba 已有的词）

	build sync.Mutex // 串行化 SetWords（重建在锁外进行，完成后原子替换）
	base  string     // jieba 词典原文，用于重建
}

// NewSegmenter 从 jieba 格式的词典文件（每行 "词 词频 词性"）创建分词器。
func NewSegmenter(dictPath string) (*Segmenter, error) {
	b, err := os.ReadFile(dictPath)
	if err != nil {
		return nil, fmt.Errorf("加载分词词典: %w", err)
	}
	s := &Segmenter{base: string(b), words: map[string]bool{}}
	if s.seg, err = s.newGSE(nil); err != nil {
		return nil, err
	}
	return s, nil
}

// hmmOnce 保证 gse 的 HMM 模型只加载一次。gse 把 HMM 模型存放在包级 map（hmm.probEmit）中，
// 每个 gse.Segmenter 加载词典时默认都会重新写入这些 map；SetWords 重建分词器时若与查询（Cut 读这些 map）并发，
// 会触发 "concurrent map read and map write" 致命错误。因此新建的 gse 分词器一律 NotLoadHMM，模型在此处加载一次。
var hmmOnce sync.Once

func loadHMMOnce() {
	hmmOnce.Do(func() { (&gse.Segmenter{}).LoadModel() })
}

func (s *Segmenter) newGSE(words []string) (*gse.Segmenter, error) {
	loadHMMOnce()
	g := &gse.Segmenter{SkipLog: true, NotLoadHMM: true}
	if err := g.LoadDictStr(s.base); err != nil {
		return nil, fmt.Errorf("加载分词词典: %w", err)
	}
	if len(words) == 0 {
		return g, nil
	}
	for _, w := range words {
		if err := g.AddToken(w, customWordFreq); err != nil {
			return nil, fmt.Errorf("加入自定义词 %q: %w", w, err)
		}
	}
	g.CalcToken()
	return g, nil
}

// ValidCustomWord 报告 w 能否作为自定义词：1–32 个字符、不含空白字符（第 13.2.1 节）。
func ValidCustomWord(w string) bool {
	n := utf8.RuneCountInString(w)
	return n >= 1 && n <= MaxCustomWordRunes && strings.IndexFunc(w, unicode.IsSpace) < 0
}

// SetWords 把自定义词（企业词典 + 业务词）设为 words，返回本次新加入的词（排序）。每项去掉首尾空白；
// 不合法的词（ValidCustomWord）与 jieba 词典已有的词忽略。词集变化时从 jieba 词典重建分词器（约 1 秒，
// 在锁外进行，期间查询使用旧分词器），完成后原子替换。
func (s *Segmenter) SetWords(words []string) ([]string, error) {
	s.build.Lock()
	defer s.build.Unlock()
	s.mu.RLock()
	cur, g := s.words, s.seg
	want := map[string]bool{}
	for _, w := range words {
		w = strings.TrimSpace(w)
		if !ValidCustomWord(w) || want[w] {
			continue
		}
		if _, _, known := g.Find(w); known && !cur[w] {
			continue // jieba 已有：不改变其词频
		}
		want[w] = true
	}
	s.mu.RUnlock()
	var added []string
	for w := range want {
		if !cur[w] {
			added = append(added, w)
		}
	}
	sort.Strings(added)
	if len(added) == 0 && len(want) == len(cur) {
		return nil, nil
	}
	list := make([]string, 0, len(want))
	for w := range want {
		list = append(list, w)
	}
	sort.Strings(list)
	ng, err := s.newGSE(list)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.seg, s.words = ng, want
	s.mu.Unlock()
	return added, nil
}

// Words 返回当前加入的自定义词（排序）。
func (s *Segmenter) Words() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.words))
	for w := range s.words {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// AddWords 在当前自定义词之外再加入 words（每行一个词）；空行与 # 开头的行忽略。
func (s *Segmenter) AddWords(words []string) error {
	all := s.Words()
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" && !strings.HasPrefix(w, "#") {
			all = append(all, w)
		}
	}
	_, err := s.SetWords(all)
	return err
}

// IndexTokens 是建索引时的分词：搜索引擎模式（长词同时输出其中的短词，提高召回）。
func (s *Segmenter) IndexTokens(text string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clean(s.seg.CutSearch(text, true))
}

// QueryTokens 是查询时的分词：精确模式。
func (s *Segmenter) QueryTokens(text string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clean(s.seg.Cut(text, true))
}

// clean 小写化并去掉不含字母或数字的词（空白、标点）。
func clean(in []string) []string {
	var out []string
	for _, w := range in {
		w = strings.ToLower(strings.TrimSpace(w))
		if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
			continue
		}
		out = append(out, w)
	}
	return out
}

// Join 把词列表用空格拼接，作为 to_tsvector('simple', …) / plainto_tsquery('simple', …) 的输入。
func Join(tokens []string) string { return strings.Join(tokens, " ") }
