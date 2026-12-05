// Port of DSH packages/experimental/environment-ssh-config/src/discover.ts.
//
// Discover concrete Host aliases without evaluating Match exec or opening
// network connections.
//
// DSH parses with the `ssh-config` npm package; Go has no such dependency
// (PORTING §3), so this file carries the subset that discovery needs: the
// directive/block tree, quoted values, `Include` globs and OpenSSH's
// user-directory rule for relative Include paths (PARITY.md).

package environmentsshconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// DiscoveryOptions are the inputs and outputs of one DiscoverHosts beyond its
// aliases.
type DiscoveryOptions struct {
	// Optional treats an absent File as declaring no aliases, as OpenSSH does
	// for the default user configuration.
	Optional bool
	// Directories receives every existing directory whose entries can change
	// the result: the directories of the files read, through the paths that
	// reached them and their real paths, and the directories where a missing
	// file or a new Include match can appear. Directories found before a failure
	// are added too.
	Directories map[string]struct{}
}

// DiscoverHosts reads concrete aliases from a user SSH configuration and its
// Include files, in declaration order.
func DiscoverHosts(file string, options DiscoveryOptions) ([]string, error) {
	directories := options.Directories
	if directories == nil {
		directories = map[string]struct{}{}
	}
	aliases := map[string]struct{}{}
	var order []string
	visited := map[string]struct{}{}
	active := map[string]struct{}{}

	var visit func(path string) error
	visit = func(path string) error {
		directories[existingDirectory(filepath.Dir(path))] = struct{}{}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		directories[filepath.Dir(canonical)] = struct{}{}
		if _, cycling := active[canonical]; cycling {
			return fmt.Errorf("SSH configuration Include cycle: %s", canonical)
		}
		if _, seen := visited[canonical]; seen {
			return nil
		}
		active[canonical] = struct{}{}
		text, err := os.ReadFile(canonical)
		if err != nil {
			return err
		}
		lines, err := parseSSHConfig(string(text))
		if err != nil {
			return fmt.Errorf("Cannot parse SSH configuration %s: %w", canonical, err)
		}
		var walk func(items []directive, includeAllHosts bool) error
		walk = func(items []directive, includeAllHosts bool) error {
			for _, line := range items {
				switch line.param {
				case "host":
					for _, host := range line.values {
						if host != "" && !strings.ContainsAny(host, "!*?[]") {
							if _, exists := aliases[host]; !exists {
								aliases[host] = struct{}{}
								order = append(order, host)
							}
						}
					}
				case "include":
					if includeAllHosts {
						for _, word := range line.values {
							expanded := homepaths.ExpandHomePath(word)
							pattern := expanded
							if !filepath.IsAbs(expanded) {
								pattern = filepath.Join(homeDirectory(), ".ssh", expanded)
							}
							if err := addPatternDirectories(pattern, directories); err != nil {
								return err
							}
							matches, err := filepath.Glob(pattern)
							if err != nil {
								return err
							}
							sort.Strings(matches)
							for _, included := range matches {
								if err := visit(included); err != nil {
									return err
								}
							}
						}
					}
				}
				// Conditional Includes may define aliases that do not activate
				// their containing block.
				if len(line.block) > 0 {
					nested := line.param == "host" && len(line.values) == 1 && line.values[0] == "*"
					if err := walk(line.block, nested); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(lines, true); err != nil {
			return err
		}
		delete(active, canonical)
		visited[canonical] = struct{}{}
		return nil
	}

	if options.Optional {
		if _, err := os.Lstat(file); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				directories[existingDirectory(filepath.Dir(file))] = struct{}{}
				return nil, nil
			}
			return nil, err
		}
	}
	if err := visit(file); err != nil {
		return nil, err
	}
	return order, nil
}

// directive is one parsed SSH configuration line: its lowercase parameter, its
// words and, for a block opener such as `Host`, its children.
type directive struct {
	param  string
	values []string
	block  []directive
}

// blockOpeners are the directives that start a block in OpenSSH's grammar.
func blockOpener(param string) bool {
	switch param {
	case "host", "match":
		return true
	default:
		return false
	}
}

// parseSSHConfig builds the directive tree of one configuration file.
//
// OpenSSH has two levels: top-level directives, and the directives of the
// current `Host`/`Match` block (a block runs until the next `Host`/`Match`
// line). That is the whole tree the discovery walk needs.
func parseSSHConfig(text string) ([]directive, error) {
	var top []directive
	current := &top
	for number, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words, err := splitWords(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number+1, err)
		}
		if len(words) == 0 {
			continue
		}
		item := directive{param: strings.ToLower(words[0]), values: words[1:]}
		*current = append(*current, item)
		if blockOpener(item.param) {
			topIndex := len(*current) - 1
			current = &(*current)[topIndex].block
		}
	}
	return top, nil
}

// splitWords splits one configuration line into words, honouring single and
// double quotes and backslash escapes as OpenSSH does.
func splitWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	started := false
	var quote rune
	escaped := false
	for _, char := range line {
		switch {
		case escaped:
			word.WriteRune(char)
			started = true
			escaped = false
		case char == '\\':
			escaped = true
			started = true
		case quote != 0:
			if char == quote {
				quote = 0
				continue
			}
			word.WriteRune(char)
		case char == '"' || char == '\'':
			quote = char
			started = true
		case char == ' ' || char == '\t':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		case char == '#':
			// An unquoted `#` starts a comment.
			if started {
				words = append(words, word.String())
			}
			return words, nil
		default:
			word.WriteRune(char)
			started = true
		}
	}
	if escaped {
		return nil, errors.New("trailing backslash")
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if started {
		words = append(words, word.String())
	}
	return words, nil
}

// addPatternDirectories adds the directories whose entries decide which files
// `pattern` matches, including wildcard directory segments.
func addPatternDirectories(pattern string, directories map[string]struct{}) error {
	parent := filepath.Dir(pattern)
	if !strings.ContainsAny(parent, "*?[{") {
		directories[existingDirectory(parent)] = struct{}{}
		return nil
	}
	entries, err := filepath.Glob(parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		info, statErr := os.Stat(entry)
		if statErr != nil {
			if missing(statErr) {
				continue
			}
			return statErr
		}
		if info.IsDir() {
			directories[entry] = struct{}{}
		}
	}
	return addPatternDirectories(parent, directories)
}

// existingDirectory is the nearest existing directory at or above path; a
// missing or non-directory entry defers to its parent. A file system root that
// does not exist either is returned as it is.
func existingDirectory(path string) string {
	for current := path; ; current = filepath.Dir(current) {
		if info, err := os.Stat(current); err == nil && info.IsDir() {
			return current
		} else if err != nil && !missing(err) {
			return current
		}
		if filepath.Dir(current) == current {
			return current
		}
	}
}

// missing reports a not-found error.
func missing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) ||
		strings.Contains(err.Error(), "not a directory")
}

// homeDirectory is the OS user home, matching Node's `os.homedir()`.
func homeDirectory() string {
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}
