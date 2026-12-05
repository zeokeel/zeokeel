// Port of DSH packages/experimental/forge-session/src/references.ts.
//
// Literal simple commands of a shell command line, with shell quoting and
// command separators preserved. DSH uses `shell-quote`; this port tokenizes the
// subset that helper accepts (no expansion, no substitution, balanced quotes,
// separators and `2>&1` only) with the same acceptance rules.

package forgesession

import "regexp"

// SimpleCommand is one simple command of a command line.
type SimpleCommand struct {
	// Assignments are variable assignments before the executable as written,
	// such as `GH_HOST=ghe.example`.
	Assignments []string
	// Executable is the executable word.
	Executable string
	// Words are the words after the executable, with shell quoting removed.
	Words []string
	// Standalone says whether the command is the first of a command line that
	// runs nothing else but an output filter (`head`, `tail`, `cat`), so a
	// lookup in the same shell sees the environment the command saw.
	Standalone bool
}

var (
	// dynamicWord rejects lines with a variable, command substitution, or a
	// line break: `shell-quote` calls back for every dynamic word and DSH
	// refuses the command.
	dynamicWord = regexp.MustCompile("[\\r\\n`]|\\$[A-Za-z0-9_{(@*#?$!-]")
	// balancedQuotes accepts only well-formed quoting and escapes.
	balancedQuotes = regexp.MustCompile(`^(?:[^'"\\]|\\.|'(?:[^']*)'|"(?:[^"\\]|\\.)*")*$`)
	// assignmentWord is `NAME=` at the start of a word.
	assignmentWord = regexp.MustCompile(`^[A-Za-z_][A-Za-z\d_]*=`)
)

var separators = map[string]bool{"&&": true, "||": true, ";": true, "|": true, "|&": true, "&": true}

var filters = map[string]bool{"head": true, "tail": true, "cat": true}

// shellToken is one parsed word or operator.
type shellToken struct {
	op   string
	word string
}

// shellOperators are the operators the tokenizer recognizes, longest first.
var shellOperators = []string{"&>>", "&&", "||", "|&", ">>", "<<", "&>", ";&", ";;", ">&", ">", "<", "|", "&", ";", "(", ")", "\n"}

// simpleCommands splits a command line into its literal simple commands. A line
// that names no `named` executable yields no command without tokenizing.
func simpleCommands(command string, named *regexp.Regexp) []SimpleCommand {
	if !named.MatchString(command) {
		return nil
	}
	if dynamicWord.MatchString(command) || !balancedQuotes.MatchString(command) {
		return nil
	}
	tokens, ok := tokenizeShell(command)
	if !ok {
		return nil
	}
	compound := false
	for index, token := range tokens {
		if token.op == "" {
			continue
		}
		next := ""
		if index+1 < len(tokens) {
			next = tokens[index+1].word
			if tokens[index+1].op != "" {
				next = ""
			}
		}
		if token.op == "&&" || token.op == "||" || token.op == ";" || token.op == "&" {
			compound = true
		} else if (token.op == "|" || token.op == "|&") && (next == "" || !filters[next]) {
			compound = true
		}
	}
	commands := []SimpleCommand{}
	words := []string{}
	first := true
	unsupported := false
	flush := func() {
		if !unsupported {
			if simple, ok := simpleOf(words, first && !compound); ok {
				commands = append(commands, simple)
			}
		}
		words = nil
		first = false
		unsupported = false
	}
	for index := 0; index < len(tokens); index++ {
		token := tokens[index]
		switch {
		case token.op == "":
			words = append(words, token.word)
		case separators[token.op]:
			flush()
		case token.op == ">&" && len(words) > 0 && words[len(words)-1] == "2" && index+1 < len(tokens) && tokens[index+1].op == "" && tokens[index+1].word == "1":
			words = words[:len(words)-1]
			index++
		default:
			unsupported = true
		}
	}
	flush()
	return commands
}

// simpleOf reads the assignments, executable, and words of one simple command,
// after an optional `env`.
func simpleOf(words []string, standalone bool) (SimpleCommand, bool) {
	executable := 0
	if len(words) > 0 && words[0] == "env" {
		executable = 1
	}
	assignments := []string{}
	for _, word := range words[minInt(executable, len(words)):] {
		if !assignmentWord.MatchString(word) {
			break
		}
		assignments = append(assignments, word)
		executable++
	}
	if executable >= len(words) {
		return SimpleCommand{}, false
	}
	return SimpleCommand{
		Assignments: assignments,
		Executable:  words[executable],
		Words:       words[executable+1:],
		Standalone:  standalone,
	}, true
}

// tokenizeShell splits a command line into words and operators, removing shell
// quoting the way `shell-quote` does. ok is false on an unterminated quote.
func tokenizeShell(command string) ([]shellToken, bool) {
	tokens := []shellToken{}
	word := []byte{}
	started := false
	flushWord := func() {
		if started {
			tokens = append(tokens, shellToken{word: string(word)})
			word = word[:0]
			started = false
		}
	}
	index := 0
	for index < len(command) {
		char := command[index]
		switch char {
		case ' ', '\t', '\v', '\f':
			flushWord()
			index++
			continue
		case '\\':
			if index+1 < len(command) {
				word = append(word, command[index+1])
				started = true
				index += 2
				continue
			}
			word = append(word, char)
			started = true
			index++
			continue
		case '\'':
			end := index + 1
			for end < len(command) && command[end] != '\'' {
				end++
			}
			if end >= len(command) {
				return nil, false
			}
			word = append(word, command[index+1:end]...)
			started = true
			index = end + 1
			continue
		case '"':
			index++
			started = true
			for {
				if index >= len(command) {
					return nil, false
				}
				if command[index] == '\\' && index+1 < len(command) {
					word = append(word, command[index+1])
					index += 2
					continue
				}
				if command[index] == '"' {
					index++
					break
				}
				word = append(word, command[index])
				index++
			}
			continue
		}
		matched := ""
		for _, op := range shellOperators {
			if index+len(op) <= len(command) && command[index:index+len(op)] == op {
				matched = op
				break
			}
		}
		if matched != "" {
			flushWord()
			tokens = append(tokens, shellToken{op: matched})
			index += len(matched)
			continue
		}
		word = append(word, char)
		started = true
		index++
	}
	flushWord()
	return tokens, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
