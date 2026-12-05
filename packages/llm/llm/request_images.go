// Port of DSH packages/llm/llm/src/request-images.ts.
//
// Retained request-image references and per-occurrence transport budgets.

package llm

import "fmt"

func base64Length(bytes int64) int64 { return (bytes + 2) / 3 * 4 }

// retainedImageBlocks returns retained image occurrences in wire order,
// including repeated references.
func retainedImageBlocks(messages []Message) []ContentBlock {
	out := []ContentBlock{}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == BlockImage && !block.Offloaded && block.Image != nil {
				out = append(out, block)
			}
		}
	}
	return out
}

// UniqueRequestImageRefs collects one reference per retained attachment, the
// first in message order.
func UniqueRequestImageRefs(messages []Message) []ImageAttachmentRef {
	seen := map[AttachmentID]bool{}
	refs := []ImageAttachmentRef{}
	for _, block := range retainedImageBlocks(messages) {
		if !seen[block.Image.AttachmentID] {
			seen[block.Image.AttachmentID] = true
			refs = append(refs, *block.Image)
		}
	}
	return refs
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

func offloadedImagePrefixCount(lengths []int64, budget LlmImageRequestBudget) int {
	var total int64
	for _, bytes := range lengths {
		total += bytes
	}
	var excessCount, excessBytes int64
	if budget.MaxImages != nil {
		excessCount = max(0, int64(len(lengths))-*budget.MaxImages)
	}
	if budget.MaxBytes != nil {
		excessBytes = max(0, total-*budget.MaxBytes)
	}
	if excessCount == 0 && excessBytes == 0 {
		return 0
	}
	countQuantum, byteQuantum := int64(1), int64(1)
	if budget.CountQuantum != nil {
		countQuantum = *budget.CountQuantum
	}
	if budget.ByteQuantum != nil {
		byteQuantum = *budget.ByteQuantum
	}
	var removeCount, removeBytes int64
	if excessCount != 0 {
		removeCount = ceilDiv(excessCount, countQuantum) * countQuantum
	}
	if excessBytes != 0 {
		removeBytes = ceilDiv(excessBytes, byteQuantum) * byteQuantum
	}
	count := 0
	var removed int64
	for _, imageBytes := range lengths {
		byteTargetMet := removeBytes == 0 || (byteQuantum == 1 && removed >= removeBytes) || (byteQuantum != 1 && removed > removeBytes)
		if int64(count) >= removeCount && byteTargetMet {
			break
		}
		removed += imageBytes
		count++
	}
	return count
}

// RequiredImageOffload counts how many more leading retained occurrences a
// route must offload before a derived request fits its budget at the exact
// byte length the route sends; zero when it fits.
func RequiredImageOffload(messages []Message, budget LlmImageRequestBudget, versionBytes func(block ContentBlock) int64) int {
	lengths := []int64{}
	for _, block := range retainedImageBlocks(messages) {
		bytes := versionBytes(block)
		if budget.Representation == "base64" {
			bytes = base64Length(bytes)
		}
		lengths = append(lengths, bytes)
	}
	return offloadedImagePrefixCount(lengths, budget)
}

// RequestImageBudgetFailure checks every retained occurrence against the
// budget of the selected wire representation; nil when the images fit.
func RequestImageBudgetFailure(
	messages []Message,
	versions map[AttachmentID]RequestImageAttachment,
	budget LlmImageRequestBudget,
	overflowMessage string,
) *LlmFailure {
	offload := RequiredImageOffload(messages, budget, func(block ContentBlock) int64 {
		return int64(versions[block.Image.AttachmentID].Bytes)
	})
	if offload == 0 {
		return nil
	}
	return &LlmFailure{
		Code:          ImageOffloadRequiredCode,
		Message:       fmt.Sprintf("%s; %d more oldest occurrence(s) must be offloaded.", overflowMessage, offload),
		OffloadImages: &offload,
	}
}
