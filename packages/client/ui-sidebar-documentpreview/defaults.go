// Port of DSH packages/client/ui-sidebar-documentpreview/src/defaults.ts (and
// the limit types of src/types.ts).

package uisidebardocumentpreview

// OfficeLimits are the retained PDF limits.
type OfficeLimits struct {
	MaxCachedEntries float64 `json:"maxCachedEntries"`
	MaxCachedBytes   float64 `json:"maxCachedBytes"`
	MaxPending       float64 `json:"maxPending"`
	MaxReaders       float64 `json:"maxReaders"`
}

// ExcelLimits are the browser spreadsheet parser and dense cell allocation limits.
type ExcelLimits struct {
	MaxBytes  float64 `json:"maxBytes"`
	MaxCells  float64 `json:"maxCells"`
	TimeoutMs float64 `json:"timeoutMs"`
}

// OfficeDefaults are the Office cache limits a Config without `office` keys resolves to.
var OfficeDefaults = OfficeLimits{MaxCachedEntries: 8, MaxCachedBytes: 64 * 1024 * 1024, MaxPending: 8, MaxReaders: 32}

// ExcelDefaults are the spreadsheet parser limits a Config without `excel` keys resolves to.
var ExcelDefaults = ExcelLimits{MaxBytes: 16 * 1024 * 1024, MaxCells: 250_000, TimeoutMs: 15_000}
