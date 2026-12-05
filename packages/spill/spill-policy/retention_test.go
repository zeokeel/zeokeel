// Port of DSH packages/spill/spill-policy/tests/retention.spec.ts.

package spillpolicy

import (
	"testing"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func retainText(value string) llm.ContentBlock { return llm.TextBlock(value) }

func retainImage(name string) llm.ContentBlock {
	padded := ""
	for len(padded) < 64 {
		padded += name
	}
	ref := llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + padded[:64]), MediaType: llm.ImagePNG, Width: 1, Height: 1, Bytes: 1}
	return llm.ImageBlock(ref)
}

// textUnits is the JS `string.length` (UTF-16 code units).
func textUnits(text string) int { return len(utf16.Encode([]rune(text))) }

// retainPrice prices text by its UTF-16 length and images at 2.
func retainPrice(block llm.ContentBlock) int {
	if block.Type == llm.BlockText {
		return textUnits(block.Text)
	}
	return 2
}

func TestRetentionKeepsBothImagesAroundATruncatedMiddle(t *testing.T) {
	first, last := retainImage("a"), retainImage("b")
	result := RetainContent([]llm.ContentBlock{
		retainText("AA"), first, retainText("B1B2B3B4B5"), last, retainText("CC"),
	}, 12, retainPrice)
	eq(t, result.Head, []llm.ContentBlock{retainText("AA"), first, retainText("B1")})
	eq(t, result.Tail, []llm.ContentBlock{retainText("B5"), last, retainText("CC")})
	eq(t, result.OmittedBytes, 6)
	eq(t, result.OmittedImages, 0)
}

func TestRetentionOmitsAMiddleImageWithItsSurroundingText(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{
		retainText("AAAAAAAAAAAAAAAAAAAA"), retainImage("a"), retainText("CCCCCCCCCCCCCCCCCCCC"),
	}, 10, retainPrice)
	eq(t, result.Head, []llm.ContentBlock{retainText("AAAAA")})
	eq(t, result.Tail, []llm.ContentBlock{retainText("CCCCC")})
	eq(t, result.OmittedBytes, 30)
	eq(t, result.OmittedImages, 1)
}

func TestRetentionDoesNotCrossAnImageThatCannotFit(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{retainText("A"), retainImage("a"), retainText("B")}, 6,
		func(block llm.ContentBlock) int {
			if block.Type == llm.BlockImage {
				return 5
			}
			return retainPrice(block)
		})
	eq(t, result.Head, []llm.ContentBlock{retainText("A")})
	eq(t, result.Tail, []llm.ContentBlock{retainText("B")})
	eq(t, result.OmittedBytes, 0)
	eq(t, result.OmittedImages, 1)
}

func TestRetentionNeverDuplicatesOverlappingContent(t *testing.T) {
	content := []llm.ContentBlock{retainText("AB"), retainImage("a"), retainText("CD")}
	result := RetainContent(content, 100, retainPrice)
	eq(t, append(append([]llm.ContentBlock{}, result.Head...), result.Tail...), content)
	eq(t, result.OmittedBytes, 0)
	eq(t, result.OmittedImages, 0)
}

func TestRetentionOmitsEverythingWhenNoticesConsumeTheBudget(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{retainText("雪"), retainImage("a")}, 0, retainPrice)
	eq(t, result.Head, []llm.ContentBlock{})
	eq(t, result.Tail, []llm.ContentBlock{})
	eq(t, result.OmittedBytes, 3)
	eq(t, result.OmittedImages, 1)
}

func TestRetentionOmitsATextSuffixWhoseFramingExceedsTheBudget(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{retainText("ABC")}, 4,
		func(block llm.ContentBlock) int { return textUnits(block.Text) + 4 })
	eq(t, result.Head, []llm.ContentBlock{})
	eq(t, result.Tail, []llm.ContentBlock{})
	eq(t, result.OmittedBytes, 3)
	eq(t, result.OmittedImages, 0)
}

func TestRetentionDropsAnIncompleteSurrogateAtThePrefix(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{retainText("A😀middleZ")}, 4, retainPrice)
	eq(t, result.Head, []llm.ContentBlock{retainText("A")})
	eq(t, result.Tail, []llm.ContentBlock{retainText("eZ")})
	eq(t, result.OmittedBytes, len("😀middl"))
}

func TestRetentionDoesNotSplitASurrogateAtEitherEnd(t *testing.T) {
	result := RetainContent([]llm.ContentBlock{retainText("A😀middle😀Z")}, 5, retainPrice)
	eq(t, result.Head, []llm.ContentBlock{retainText("A😀")})
	eq(t, result.Tail, []llm.ContentBlock{retainText("Z")})
	eq(t, result.OmittedBytes, len("middle😀"))
}
