package botchannel

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSeenSet_DedupLimitAndTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	s := newSeenSet(2, time.Hour, func() time.Time { return now })
	assert.True(t, s.add("a"))
	assert.False(t, s.add("a"))
	assert.True(t, s.add("b"))
	assert.True(t, s.add("c")) // 淘汰 a
	assert.True(t, s.add("a"), "超过容量后最旧的被淘汰")
	now = now.Add(2 * time.Hour)
	assert.True(t, s.add("c"), "超过时长的视为没见过")
}
