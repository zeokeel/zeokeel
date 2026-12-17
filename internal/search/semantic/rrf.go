package semantic

import (
	"sort"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/search"
)

// RRFK 是倒数排名融合的常数 k（第 13.3 节）。
const RRFK = 60

// FuseRRF 用倒数排名融合（Reciprocal Rank Fusion）合并多个已排序的候选列表：
// 记录 (对象, ID) 的得分为 Σ 1/(k + 名次)，名次从 1 起；按得分降序，同分按首次出现的顺序。
func FuseRRF(k int, lists ...[]search.Candidate) []search.Candidate {
	type key struct {
		obj string
		id  uuid.UUID
	}
	idx := map[key]int{}
	var out []search.Candidate
	for _, l := range lists {
		for rank, c := range l {
			kk := key{c.ObjectID, c.RecordID}
			s := 1 / float64(k+rank+1)
			if i, ok := idx[kk]; ok {
				out[i].Score += s
				continue
			}
			idx[kk] = len(out)
			out = append(out, search.Candidate{ObjectID: c.ObjectID, RecordID: c.RecordID, Score: s})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}
