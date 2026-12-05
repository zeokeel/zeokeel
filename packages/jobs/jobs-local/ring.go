// Port of DSH packages/jobs/jobs-local/src/ring.ts.
//
// The bounded output ring behind one job: chunks at absolute byte offsets,
// head eviction that never moves an assigned offset, and non-consuming reads
// from any offset.

package jobslocal

import "github.com/zeokeel/zeokeel/packages/jobs/jobs"

// ringChunk is one retained ring entry; bytes caches the chunk's UTF-8 length.
type ringChunk struct {
	at        int64
	text      string
	bytes     int64
	channel   jobs.JobChannel
	gapBefore bool
}

// utf8Tail is the UTF-8-safe tail of text no longer than maxBytes: the byte
// cut advances past continuation bytes so the surviving text never starts
// inside a code point.
func utf8Tail(text string, maxBytes int64) string {
	start := int64(len(text)) - maxBytes
	if start < 0 {
		start = 0
	}
	for start < int64(len(text)) && text[start]&0xC0 == 0x80 {
		start++
	}
	return text[start:]
}

// OutputRing keeps offsets absolute across eviction: Earliest only ever
// advances. It is not synchronized; the registry guards it.
type OutputRing struct {
	// chunks are the retained chunks in offset order.
	chunks []*ringChunk
	// RetainedBytes is the sum of the retained chunks' byte lengths.
	RetainedBytes int64
	// Total is the total UTF-8 bytes ever appended — the offset the next
	// chunk starts at.
	Total int64
	// Earliest is the offset of the oldest retained byte (Total when nothing
	// is retained).
	Earliest int64
}

// Append appends one chunk and trims the head to limit (the retention cap in
// UTF-8 bytes after this append). It returns false when the chunk was empty
// and nothing changed.
func (r *OutputRing) Append(text string, options jobs.JobAppendOptions, limit int64) bool {
	if len(text) == 0 {
		return false
	}
	bytes := int64(len(text))
	r.chunks = append(r.chunks, &ringChunk{at: r.Total, text: text, bytes: bytes, channel: options.Channel, gapBefore: options.GapBefore})
	r.Total += bytes
	r.RetainedBytes += bytes
	r.Trim(limit)
	return true
}

// Trim drops retained head chunks until the ring fits limit; a single
// oversized chunk keeps only its UTF-8-safe tail with a gapBefore marker.
func (r *OutputRing) Trim(limit int64) {
	for r.RetainedBytes > limit && len(r.chunks) > 1 {
		dropped := r.chunks[0]
		r.chunks[0] = nil
		r.chunks = r.chunks[1:]
		r.RetainedBytes -= dropped.bytes
	}
	if len(r.chunks) == 1 && r.chunks[0].bytes > limit {
		single := r.chunks[0]
		tail := utf8Tail(single.text, limit)
		tailBytes := int64(len(tail))
		single.at += single.bytes - tailBytes
		single.text = tail
		single.bytes = tailBytes
		single.gapBefore = true
		r.RetainedBytes = tailBytes
	}
	if len(r.chunks) > 0 {
		r.Earliest = r.chunks[0].at
	} else {
		r.Earliest = r.Total
	}
}

// ReadFrom returns the retained chunks overlapping [from, Total) as fresh
// wire chunks, the resume offset, and whether bytes before them were evicted.
func (r *OutputRing) ReadFrom(from int64) jobs.JobOutputRead {
	chunks := []jobs.JobChunk{}
	for _, chunk := range r.chunks {
		if chunk.at+chunk.bytes <= from {
			continue
		}
		chunks = append(chunks, jobs.JobChunk{At: chunk.at, Text: chunk.text, Channel: chunk.channel, GapBefore: chunk.gapBefore})
	}
	return jobs.JobOutputRead{Chunks: chunks, Next: r.Total, Lossy: from < r.Earliest}
}
