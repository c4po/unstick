// Package classify is the server-side risk floor. Defence in depth: the *agent* says how risky it thinks an action
// is, but a compromised or prompt-injected agent can lie, so the hub also looks at the command itself. The final risk
// is max(agent claim, this). Heuristics only: they raise the bar, they are not a sandbox.
//
// The patterns run on attacker-controlled text, so every run is bounded ({0,500}); Go's regexp is linear anyway.
package classify

import (
	"regexp"
	"strings"

	"github.com/c4po/unstick/hub/internal/jsre"
	"github.com/c4po/unstick/hub/internal/model"
)

// rule is a JavaScript-flavoured pattern and whether it was written with the /i flag.
type rule struct {
	src        string
	ignoreCase bool
}

func i(src string) rule { return rule{src, true} }  // case-insensitive
func s(src string) rule { return rule{src, false} } // case-sensitive

func compile(rules []rule) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(rules))
	for n, r := range rules {
		out[n] = jsre.MustCompile(r.src, r.ignoreCase)
	}
	return out
}

var highRules = compile([]rule{
	i(`\brm\s+(-[a-z]{0,10}r[a-z]{0,10}f|-[a-z]{0,10}f[a-z]{0,10}r|--recursive)\b`),
	i(`\bterraform\s+(apply|destroy|import|state\s+rm)\b`),
	i(`\bgit\s+push\b[^\n]{0,500}(--force\b|--force-with-lease\b|\s-f\b)`),
	i(`\bgit\s+(reset\s+--hard|clean\s+-[a-z]{0,10}f)`),
	i(`\bkubectl\s+(delete|apply|drain|replace|patch|scale)\b`),
	i(`\bhelm\s+(uninstall|delete|upgrade|install)\b`),
	i(`\bdrop\s+(table|database|schema)\b|\btruncate\s+table\b|\bdelete\s+from\b`),
	i(`\|\s*(sudo\s+)?(ba|z)?sh\b`),
	i(`\bsudo\b`),
	i(`\bmkfs\b|\bdd\s+if=|>\s*\/dev\/(sd|nvme|disk)`),
	i(`\bgcloud\b[^\n]{0,500}\b(delete|destroy)\b`),
	i(`\baws\b[^\n]{0,500}\b(delete|terminate|rm\b)`),
	i(`\bbq\s+(rm|rmdir)\b`),
	i(`\bchmod\s+-R\b|\bchown\s+-R\b`),
	s(`--no-verify\b`),
	i(`\b(npm|pnpm|yarn)\s+publish\b|\bcargo\s+publish\b|\btwine\s+upload\b`),
	i(`\bgh\s+(repo\s+delete|release\s+delete|secret\s+set)\b`),
})

var mediumRules = compile([]rule{
	i(`\bgit\s+push\b`),
	i(`\bcurl\b[^\n]{0,500}(-X\s*(POST|PUT|PATCH|DELETE)|\s-d\b|--data)`),
	i(`\bdocker\s+(push|rm|rmi|system\s+prune|run)\b`),
	i(`\b(npm|pnpm|yarn|pip|pip3|brew|apt|apt-get|gem|cargo)\s+(i|install|add|remove|uninstall)\b`),
	i(`\bprod(uction)?\b`),
	i(`\b(\.env|id_rsa|credentials|secrets?)\b`),
})

var patchSecrets = jsre.MustCompile(`\.(env|pem|key)\b|\/\.ssh\/|\/\.aws\/`, true)

func anyMatch(res []*regexp.Regexp, text string) bool {
	for _, re := range res {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// Classify returns "low", "medium" or "high" for an action as the agent sent it.
func Classify(a model.RawAction) string {
	var parts []string
	if a.Command != "" {
		parts = append(parts, a.Command)
	}
	if a.Detail != "" {
		parts = append(parts, a.Detail)
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		return "low"
	}
	switch a.Kind {
	case "bash", "sh", "other", "tool":
		if anyMatch(highRules, text) {
			return "high"
		}
		if anyMatch(mediumRules, text) {
			return "medium"
		}
	}
	if a.Kind == "patch" && patchSecrets.MatchString(text) {
		return "high"
	}
	return "low"
}
