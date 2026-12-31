package vessel

import "strings"

const shellRefused = "refused: this vessel may not use redirections, substitutions or line breaks"

// shellParts splits a command into its simple parts, at | || && ; & outside quotes, and says
// why it may not run ("" when it may): a line break, a substitution ($ or a backquote, also in
// double quotes), a < or a redirection that writes a file. Single quotes keep everything as
// data; a backslash makes the next character data; | ; & > in double quotes are data. A
// redirection to /dev/null (>/dev/null, 2>/dev/null, &>/dev/null) and N>&M write no file:
// they are dropped from the part.
func shellParts(command string) ([]string, string) {
	var parts []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == '\n' || c == '\r':
			return nil, shellRefused
		case quote == '\'':
			cur.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
		case c == '\\':
			cur.WriteByte(c)
			if i++; i < len(command) {
				if command[i] == '\n' || command[i] == '\r' {
					return nil, shellRefused
				}
				cur.WriteByte(command[i])
			}
		case c == '$' || c == '`':
			return nil, shellRefused
		case quote == '"':
			cur.WriteByte(c)
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			cur.WriteByte(c)
		case c == '<':
			return nil, shellRefused
		case c == '>' || c == '&' && i+1 < len(command) && command[i+1] == '>':
			if c == '&' {
				i++
			} else if s := strings.TrimRight(cur.String(), "0123456789"); s == "" || s[len(s)-1] == ' ' || s[len(s)-1] == '\t' {
				cur.Reset() // the fd of 2>/dev/null is no word of the command
				cur.WriteString(s)
			}
			end := fdRedirect(command, i)
			if end < 0 {
				return nil, shellRefused
			}
			i = end - 1
			cur.WriteByte(' ')
		case c == '|' || c == ';' || c == '&':
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil, "refused: a quote is not closed"
	}
	return append(parts, cur.String()), ""
}

// fdRedirect is where the redirection whose > is at command[i] ends when it writes no file
// (>/dev/null, >>/dev/null, >&2, >&-), else -1.
func fdRedirect(command string, i int) int {
	j := i + 1
	if j < len(command) && command[j] == '>' {
		j++
	}
	end := func(k int) bool { return k >= len(command) || strings.IndexByte(" \t;|&", command[k]) >= 0 }
	if j < len(command) && command[j] == '&' {
		k := j + 1
		for k < len(command) && command[k] >= '0' && command[k] <= '9' {
			k++
		}
		if k == j+1 && k < len(command) && command[k] == '-' {
			k++
		}
		if k > j+1 && end(k) {
			return k
		}
		return -1
	}
	for j < len(command) && (command[j] == ' ' || command[j] == '\t') {
		j++
	}
	if k := j + len("/dev/null"); strings.HasPrefix(command[j:], "/dev/null") && end(k) {
		return k
	}
	return -1
}
