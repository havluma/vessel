package vessel

import "testing"

// A | ; & inside quotes, or escaped, is data, not a split; 2>/dev/null, >/dev/null and N>&M
// write no file; a real pipe, a real write and a substitution are still refused (1 Dec log
// measurement: the first were refused).
func TestCommandAllowedQuotesAndFdRedirects(t *testing.T) {
	cmds := []string{"maren *", "git *", "echo hi"}
	for _, c := range []struct {
		cmd string
		ok  bool
	}{
		{`maren say "a | b"`, true},
		{`maren wake 'x; y && z'`, true},
		{`grep -e "a\|b" f`, true},
		{`grep -e 'a\|b' f | head`, true},
		{`grep -E "a|b" f 2>/dev/null`, true},
		{`grep a\|b f`, true},
		{`maren say "say \"a|b\" now"`, true},
		{`maren say "it's | ok"`, true},
		{`maren say 'a > b'`, true},
		{`ls 2>/dev/null`, true},
		{`ls 2> /dev/null`, true},
		{`ls >/dev/null`, true},
		{`ls > /dev/null 2>&1`, true},
		{`ls &>/dev/null`, true},
		{`ls 2>&1 | head -3`, true},
		{`git log 1>&2`, true},
		{`git log >&2`, true},
		{`grep -q "a|b" f 2>/dev/null && echo hi`, true},
		{`ls > f`, false},
		{`ls 2>f`, false},
		{`ls 2> /dev/nullx`, false},
		{`ls >/dev/null/x`, false},
		{`ls >&f`, false},
		{`ls 2>&1x`, false},
		{`ls > /dev/null > f`, false},
		{`ls >/dev/null; rm f`, false},
		{`maren say "a|b" | rm f`, false},
		{`maren say "a|b"; rm f`, false},
		{`maren say "a" | tee f`, false},
		{`maren say "a|b" && rm f`, false},
		{`maren say "a" & rm f`, false},
		{`maren say \"a | rm f`, false},
		{`maren say "a | rm f`, false},
		{`maren say 'a | rm f`, false},
		{`maren say "$(rm f)"`, false},
		{"maren say \"`rm f`\"", false},
		{`maren say "${X}"`, false},
		{`maren say $X`, false},
		{"maren say \"a\nb\"", false},
		{`maren say "a" < f`, false},
		{`maren say "a" > "f"`, false},
	} {
		if why := CommandAllowed(cmds, c.cmd); (why == "") != c.ok {
			t.Errorf("%q: ok %v, got %q", c.cmd, c.ok, why)
		}
	}
}
