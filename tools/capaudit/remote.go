// Remote face: the namespace/method pairs a DSH package exposes to the browser.
//
// The authority is the generated Typert descriptor in the published npm
// artifact (`frontend/node_modules/@deepseek-ai/<pkg>/lib/typert.remote-client.js`
// and `typert.host.js`), exactly as tools/wireaudit reads it (docs/PORTING.md §5).
// Only the `ns/method` keys are needed here — params and result shapes belong to
// wireaudit — so this reads the descriptor's `methods` object keys and nothing
// else.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type remoteMethod struct {
	Endpoint string // "namespace/method"
	Face     string // "client" or "host"
	File     string // repo-relative descriptor path
	Line     int
}

// scanTypertDescriptors returns the Remote methods per DSH package name.
func scanTypertDescriptors(root string) (map[string][]remoteMethod, []unresolved) {
	out := map[string][]remoteMethod{}
	var problems []unresolved
	patterns := []string{
		filepath.Join(root, "*", "lib", "typert.remote-client.js"),
		filepath.Join(root, "*", "lib", "typert.host.js"),
	}
	var files []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			problems = append(problems, unresolved{Face: "remote", Where: pattern, Reason: "glob 失败：" + err.Error()})
			continue
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		// Not fatal: a checkout without `make frontend` simply has no Remote
		// descriptors, and the report says so instead of claiming zero methods.
		problems = append(problems, unresolved{Face: "remote", Where: root, Reason: "没有 Typert 描述符（需要先 make frontend）；Remote 面两侧都按空集比"})
		return out, problems
	}
	sort.Strings(files)
	for _, path := range files {
		pkgName := descriptorPackageName(path)
		if pkgName == "" {
			problems = append(problems, unresolved{Face: "remote", Where: relToRepo(path), Reason: "描述符所属包名无法解析"})
			continue
		}
		face := "client"
		if strings.HasSuffix(path, "typert.host.js") {
			face = "host"
		}
		methods, err := descriptorMethods(path, face)
		if err != nil {
			problems = append(problems, unresolved{Face: "remote", Where: relToRepo(path), Reason: "描述符解析失败：" + err.Error()})
			continue
		}
		out[pkgName] = append(out[pkgName], methods...)
	}
	return out, problems
}

// descriptorPackageName reads the sibling package.json's name.
func descriptorPackageName(path string) string {
	// …/@deepseek-ai/<dir>/lib/typert.*.js → …/@deepseek-ai/<dir>/package.json
	pkgJSON := filepath.Join(filepath.Dir(filepath.Dir(path)), "package.json")
	raw, err := os.ReadFile(pkgJSON)
	if err != nil {
		return ""
	}
	var doc struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	return doc.Name
}

// descriptorMethods reads the keys of the `methods` object inside
// `createTypertRemoteInfo({ …, methods: { 'ns/method': … } })`.
func descriptorMethods(path, face string) ([]remoteMethod, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	toks, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	rel := relToRepo(path)
	var out []remoteMethod
	for i := 0; i < len(toks); i++ {
		if !(toks[i].kind == tkIdent && toks[i].text == "createTypertRemoteInfo") {
			continue
		}
		if i+2 >= len(toks) || !toks[i+1].punctOne() || toks[i+1].text != "(" || !toks[i+2].punctOne() || toks[i+2].text != "{" {
			continue
		}
		obj := i + 2
		end := findMatch(toks, obj)
		if end < 0 {
			continue
		}
		// Find the `methods` member inside the descriptor object.
		for j := obj + 1; j < end; j++ {
			if !(toks[j].kind == tkIdent && toks[j].text == "methods") {
				continue
			}
			if j+2 >= len(toks) || !toks[j+1].punctOne() || toks[j+1].text != ":" || !toks[j+2].punctOne() || toks[j+2].text != "{" {
				continue
			}
			keys, lines := objectKeys(toks, j+2)
			for k, key := range keys {
				if !strings.Contains(key, "/") {
					continue
				}
				out = append(out, remoteMethod{Endpoint: key, Face: face, File: rel, Line: lines[k]})
			}
			break
		}
		break
	}
	return out, nil
}
