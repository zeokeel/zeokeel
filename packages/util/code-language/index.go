// Port of DSH packages/util/code-language/src/index.ts.
//
// The single file-extension to syntax-highlighting language table shared by
// every code surface: the Client's document Code preview and diff review, and
// the Host read tool's persisted `lang` hint. Language ids are the grammar ids
// the Client highlighter's alias table resolves. The read tool persists a short
// `lang` id, so ReadLangHintForPath projects short ids over this table.

package codelanguage

import "strings"

type languageEntry struct {
	language   string
	extensions []string
}

// languageExtensions lists the recognized extensions per canonical language id,
// in DSH declaration order (the order CodeHighlightExtensions preserves).
// Certificate and lock extensions (`pem`, `crt`, `key`, `cer`, `lock`) stay
// unlisted; `makefile` covers only the suffix.
var languageExtensions = []languageEntry{
	{"typescript", []string{"ts", "tsx", "mts", "cts"}},
	{"javascript", []string{"js", "jsx", "mjs", "cjs"}},
	{"shellscript", []string{"sh", "bash", "zsh"}},
	{"fish", []string{"fish"}},
	{"json", []string{"json", "jsonc", "jsonl", "ndjson", "ipynb"}},
	{"csv", []string{"csv"}},
	{"python", []string{"py", "pyw", "pyi"}},
	{"ruby", []string{"rb", "rake", "gemspec"}},
	{"go", []string{"go"}},
	{"rust", []string{"rs"}},
	{"java", []string{"java"}},
	{"c", []string{"c", "h"}},
	{"cpp", []string{"cc", "cpp", "cxx", "hh", "hpp", "hxx"}},
	{"csharp", []string{"cs"}},
	{"kotlin", []string{"kt", "kts"}},
	{"swift", []string{"swift"}},
	{"php", []string{"php"}},
	{"yaml", []string{"yaml", "yml"}},
	{"toml", []string{"toml"}},
	{"ini", []string{"ini", "conf", "cfg", "properties"}},
	{"dotenv", []string{"env"}},
	{"log", []string{"log"}},
	{"diff", []string{"diff", "patch"}},
	{"http", []string{"http"}},
	{"markdown", []string{"md", "markdown"}},
	{"mdx", []string{"mdx"}},
	{"rst", []string{"rst"}},
	{"latex", []string{"tex", "sty", "cls"}},
	{"bibtex", []string{"bib"}},
	{"asciidoc", []string{"adoc"}},
	{"html", []string{"html", "htm", "xhtml"}},
	{"css", []string{"css"}},
	{"scss", []string{"scss"}},
	{"less", []string{"less"}},
	{"sql", []string{"sql"}},
	{"xml", []string{"xml", "xsd", "xsl", "xslt", "plist", "svg"}},
	{"lua", []string{"lua"}},
	{"bat", []string{"bat", "cmd"}},
	{"powershell", []string{"ps1", "psm1", "psd1"}},
	{"r", []string{"r"}},
	{"julia", []string{"jl"}},
	{"dart", []string{"dart"}},
	{"scala", []string{"scala"}},
	{"clojure", []string{"clj", "cljs", "edn"}},
	{"erlang", []string{"erl", "hrl"}},
	{"elixir", []string{"ex", "exs"}},
	{"haskell", []string{"hs"}},
	{"fsharp", []string{"fs", "fsi", "fsx"}},
	{"vb", []string{"vb"}},
	{"perl", []string{"pl", "pm"}},
	{"verilog", []string{"v"}},
	{"system-verilog", []string{"sv", "svh"}},
	{"graphql", []string{"graphql", "gql"}},
	{"proto", []string{"proto"}},
	{"hcl", []string{"tf", "tfvars", "hcl"}},
	{"nix", []string{"nix"}},
	{"vue", []string{"vue"}},
	{"svelte", []string{"svelte"}},
	{"make", []string{"makefile", "mk"}},
	{"cmake", []string{"cmake"}},
	{"groovy", []string{"gradle", "groovy"}},
}

// languages maps a lowercase extension to its canonical language id.
var languages = map[string]string{}

// CodeHighlightExtensions is every recognized filename suffix, one entry each,
// in table order; a document-preview registry uses it to claim Code-rendered
// bodies. Treat as read-only.
var CodeHighlightExtensions []string

func init() {
	for _, entry := range languageExtensions {
		for _, extension := range entry.extensions {
			if _, seen := languages[extension]; !seen {
				CodeHighlightExtensions = append(CodeHighlightExtensions, extension)
			}
			languages[extension] = entry.language
		}
	}
}

// readLangByExtension holds persisted `lang` values a language-level short id
// cannot express, keyed by the suffix that produced them. Each value is the
// exact string recorded sessions already hold and must not change.
var readLangByExtension = map[string]string{
	"tsx": "tsx", "jsx": "jsx",
	"tf": "tf", "tfvars": "tfvars", "gradle": "gradle",
}

// shortByLanguage is the short `lang` id the read card persists, keyed by
// canonical language id.
var shortByLanguage = map[string]string{
	"typescript":     "ts",
	"javascript":     "js",
	"shellscript":    "sh",
	"fish":           "fish",
	"json":           "json",
	"csv":            "csv",
	"python":         "py",
	"ruby":           "rb",
	"go":             "go",
	"rust":           "rs",
	"java":           "java",
	"c":              "c",
	"cpp":            "cpp",
	"csharp":         "cs",
	"kotlin":         "kotlin",
	"swift":          "swift",
	"php":            "php",
	"yaml":           "yaml",
	"toml":           "toml",
	"ini":            "ini",
	"dotenv":         "env",
	"log":            "log",
	"diff":           "diff",
	"http":           "http",
	"markdown":       "md",
	"mdx":            "mdx",
	"rst":            "rst",
	"latex":          "tex",
	"bibtex":         "bib",
	"asciidoc":       "adoc",
	"html":           "html",
	"css":            "css",
	"scss":           "scss",
	"less":           "less",
	"sql":            "sql",
	"xml":            "xml",
	"lua":            "lua",
	"bat":            "bat",
	"powershell":     "ps1",
	"r":              "r",
	"julia":          "jl",
	"dart":           "dart",
	"scala":          "scala",
	"clojure":        "clj",
	"erlang":         "erl",
	"elixir":         "ex",
	"haskell":        "hs",
	"fsharp":         "fs",
	"vb":             "vb",
	"perl":           "pl",
	"verilog":        "v",
	"system-verilog": "sv",
	"graphql":        "graphql",
	"proto":          "proto",
	"hcl":            "hcl",
	"nix":            "nix",
	"vue":            "vue",
	"svelte":         "svelte",
	"make":           "make",
	"cmake":          "cmake",
	"groovy":         "groovy",
}

// extensionForPath returns the lowercase text after the last dot of the final
// path segment (either separator); ok is false when the segment has no dot.
// The lowercase folding matches JS toLowerCase for the ASCII table keys.
func extensionForPath(path string) (string, bool) {
	slash := max(strings.LastIndex(path, "/"), strings.LastIndex(path, "\\"))
	base := path[slash+1:]
	dot := strings.LastIndex(base, ".")
	if dot < 0 {
		return "", false
	}
	return strings.ToLower(base[dot+1:]), true
}

// LanguageForPath derives the syntax-highlighting language from a filename or
// path, case insensitively. A leading dot is still the separator, so `.env`
// resolves to `dotenv` while an unlisted dotfile and an extensionless name
// return ok=false. Both path separators are recognized.
func LanguageForPath(path string) (string, bool) {
	extension, ok := extensionForPath(path)
	if !ok {
		return "", false
	}
	language, ok := languages[extension]
	return language, ok
}

// ReadLangHintForPath derives the Host read card's persisted `lang` hint from a
// read path's extension: the language's short name, overridden where the
// suffix names itself better (`tsx`, `tf`, `gradle`). An unrecognized suffix
// returns ok=false, so the card renders as plain text.
func ReadLangHintForPath(path string) (string, bool) {
	extension, ok := extensionForPath(path)
	if !ok {
		return "", false
	}
	canonical, ok := languages[extension]
	if !ok {
		return "", false
	}
	if hint, ok := readLangByExtension[extension]; ok {
		return hint, true
	}
	hint, ok := shortByLanguage[canonical]
	return hint, ok
}
