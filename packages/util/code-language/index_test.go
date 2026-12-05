// Port of DSH packages/util/code-language/tests/code-language.spec.ts.

package codelanguage

import "testing"

func lang(path string) string {
	language, ok := LanguageForPath(path)
	if !ok {
		return "<undefined>"
	}
	return language
}

func hint(path string) string {
	h, ok := ReadLangHintForPath(path)
	if !ok {
		return "<undefined>"
	}
	return h
}

const undef = "<undefined>"

func TestLanguageForPathResolves(t *testing.T) {
	cases := [][2]string{
		{"build.bat", "bat"}, {"build.cmd", "bat"}, {"deploy.ps1", "powershell"},
		{"module.psm1", "powershell"}, {"data.psd1", "powershell"}, {"config.fish", "fish"},
		{"app.properties", "ini"}, {"app.conf", "ini"}, {"app.cfg", "ini"},
		{".env", "dotenv"}, {"server.log", "log"},
		{"change.diff", "diff"}, {"fix.patch", "diff"}, {"api.http", "http"},
		{"notebook.ipynb", "json"}, {"table.csv", "csv"},
		{"guide.rst", "rst"}, {"paper.tex", "latex"}, {"style.sty", "latex"},
		{"doc.cls", "latex"}, {"refs.bib", "bibtex"}, {"Info.plist", "xml"},
		{"logo.svg", "xml"}, {"manual.adoc", "asciidoc"},
		{"analysis.r", "r"}, {"model.jl", "julia"}, {"main.dart", "dart"},
		{"Main.scala", "scala"}, {"core.clj", "clojure"}, {"ui.cljs", "clojure"},
		{"data.edn", "clojure"}, {"app.erl", "erlang"}, {"app.hrl", "erlang"},
		{"app.ex", "elixir"}, {"app.exs", "elixir"}, {"Main.hs", "haskell"},
		{"Types.fs", "fsharp"}, {"Types.fsi", "fsharp"}, {"script.fsx", "fsharp"},
		{"Form.vb", "vb"}, {"script.pl", "perl"}, {"Module.pm", "perl"},
		{"top.v", "verilog"}, {"top.sv", "system-verilog"}, {"defs.svh", "system-verilog"},
		{"schema.graphql", "graphql"}, {"query.gql", "graphql"}, {"message.proto", "proto"},
		{"main.tf", "hcl"}, {"terraform.tfvars", "hcl"}, {"stack.hcl", "hcl"}, {"build.groovy", "groovy"},
		{"flake.nix", "nix"}, {"App.vue", "vue"}, {"App.svelte", "svelte"},
		{"Makefile", undef}, {"build.mk", "make"}, {"CMakeLists.cmake", "cmake"},
		{"build.gradle", "groovy"},
	}
	for _, c := range cases {
		if got := lang(c[0]); got != c[1] {
			t.Errorf("LanguageForPath(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestLanguageForPathAgreedExtensions(t *testing.T) {
	for path, want := range map[string]string{
		"src/a.ts": "typescript", "src/a.TSX": "typescript", "/abs/module.mjs": "javascript",
		"conf.yml": "yaml", "README.md": "markdown", `C:\src\main.rs`: "rust",
	} {
		if got := lang(path); got != want {
			t.Errorf("%q = %q, want %q", path, got, want)
		}
	}
}

func TestLanguageForPathPreviewSuffixes(t *testing.T) {
	for _, extension := range []string{"jsonl", "ndjson", "pyw", "pyi", "rake", "gemspec", "hh", "hxx", "kts", "xhtml", "xsd", "xsl", "xslt"} {
		if lang("file."+extension) == undef {
			t.Errorf("%s unresolved", extension)
		}
	}
}

func TestLanguageForPathCaseAndWindowsSeparators(t *testing.T) {
	for path, want := range map[string]string{
		`C:\path\X.PS1`: "powershell", `C:\Proj\Build.CMD`: "bat", `dir\sub\Main.SCALA`: "scala",
	} {
		if got := lang(path); got != want {
			t.Errorf("%q = %q, want %q", path, got, want)
		}
	}
}

func TestLanguageForPathUndefined(t *testing.T) {
	for _, path := range []string{
		"a.py.bak", "archive.tar.gz", "/dir.py/plain", "dir.ts/README",
		".gitignore", "/etc/hosts", "trailingdot.", "data.unknownext",
		"foo.constructor", "foo.__proto__", "foo.toString", "foo.hasOwnProperty",
		"secret.pem", "secret.crt", "secret.key", "secret.cer", "secret.lock",
		"table.tsv",
	} {
		if got := lang(path); got != undef {
			t.Errorf("%q = %q, want undefined", path, got)
		}
	}
}

func TestReadLangHintKeepsRecordedHints(t *testing.T) {
	for path, want := range map[string]string{
		"src/a.ts": "ts", "src/a.tsx": "tsx", "src/a.mts": "ts", "src/a.cts": "ts",
		"src/a.js": "js", "src/a.jsx": "jsx", "src/a.mjs": "js", "src/a.cjs": "js",
		"src/a.jsonc": "json", "src/a.cc": "cpp", "src/a.hpp": "cpp", "src/a.sh": "sh",
		"src/a.kt": "kotlin", "README.md": "md", "README.markdown": "md", "page.htm": "html",
	} {
		if got := hint(path); got != want {
			t.Errorf("%q = %q, want %q", path, got, want)
		}
	}
}

func TestReadLangHintShortIDs(t *testing.T) {
	for path, want := range map[string]string{
		"build.ps1": "ps1", "table.csv": "csv", ".env": "env", "infra.tf": "tf",
		"paper.tex": "tex", "server.log": "log", "message.proto": "proto",
		"nomad.hcl": "hcl", "main.tf": "tf", "terraform.tfvars": "tfvars",
		"build.gradle": "gradle", "build.groovy": "groovy",
	} {
		if got := hint(path); got != want {
			t.Errorf("%q = %q, want %q", path, got, want)
		}
	}
}

// Transcribed rather than read from the implementation, as in DSH.
var specShortByLanguage = map[string]string{
	"typescript": "ts", "javascript": "js", "shellscript": "sh", "fish": "fish", "json": "json", "csv": "csv",
	"python": "py", "ruby": "rb", "go": "go", "rust": "rs", "java": "java", "c": "c", "cpp": "cpp",
	"csharp": "cs", "kotlin": "kotlin", "swift": "swift", "php": "php", "yaml": "yaml",
	"toml": "toml", "ini": "ini", "dotenv": "env", "log": "log", "diff": "diff", "http": "http",
	"markdown": "md", "mdx": "mdx", "rst": "rst", "latex": "tex", "bibtex": "bib",
	"asciidoc": "adoc", "html": "html", "css": "css", "scss": "scss", "less": "less", "sql": "sql",
	"xml": "xml", "lua": "lua", "bat": "bat", "powershell": "ps1", "r": "r", "julia": "jl",
	"dart": "dart", "scala": "scala", "clojure": "clj", "erlang": "erl", "elixir": "ex",
	"haskell": "hs", "fsharp": "fs", "vb": "vb", "perl": "pl", "verilog": "v",
	"system-verilog": "sv", "graphql": "graphql", "proto": "proto", "hcl": "hcl", "nix": "nix",
	"vue": "vue", "svelte": "svelte", "make": "make", "cmake": "cmake", "groovy": "groovy",
}

func TestReadLangHintEverySuffix(t *testing.T) {
	allowed := map[string]bool{"tsx": true, "jsx": true, "tf": true, "tfvars": true, "gradle": true}
	for _, short := range specShortByLanguage {
		allowed[short] = true
	}
	for _, extension := range CodeHighlightExtensions {
		h := hint("file." + extension)
		if h == undef || !allowed[h] {
			t.Errorf("%s -> %q", extension, h)
		}
	}
}

func TestReadLangHintUndefined(t *testing.T) {
	for _, path := range []string{".gitignore", "/etc/hosts", "trailingdot.", "data.unknownext", "foo.constructor"} {
		if got := hint(path); got != undef {
			t.Errorf("%q = %q", path, got)
		}
	}
}

func TestCodeHighlightExtensions(t *testing.T) {
	seen := map[string]bool{}
	for _, extension := range CodeHighlightExtensions {
		if seen[extension] {
			t.Errorf("duplicate %s", extension)
		}
		seen[extension] = true
		if lang("file."+extension) == undef {
			t.Errorf("%s unresolved", extension)
		}
	}
	if len(CodeHighlightExtensions) <= 100 {
		t.Errorf("len = %d", len(CodeHighlightExtensions))
	}
}
