/**
 * Server-side risk floor. Defence in depth: the *agent* says how risky it thinks
 * an action is, but a compromised or prompt-injected agent can lie, so the hub
 * also looks at the command itself. Final risk = max(agent claim, token floor, this).
 * Heuristics only — they raise the bar, they are not a sandbox.
 * Runs on attacker-controlled text on the hub's event loop: every run is bounded ({0,500}) so matching stays linear.
 */
const HIGH = [
  /\brm\s+(-[a-z]{0,10}r[a-z]{0,10}f|-[a-z]{0,10}f[a-z]{0,10}r|--recursive)\b/i,
  /\bterraform\s+(apply|destroy|import|state\s+rm)\b/i,
  /\bgit\s+push\b[^\n]{0,500}(--force\b|--force-with-lease\b|\s-f\b)/i,
  /\bgit\s+(reset\s+--hard|clean\s+-[a-z]{0,10}f)/i,
  /\bkubectl\s+(delete|apply|drain|replace|patch|scale)\b/i,
  /\bhelm\s+(uninstall|delete|upgrade|install)\b/i,
  /\bdrop\s+(table|database|schema)\b|\btruncate\s+table\b|\bdelete\s+from\b/i,
  /\|\s*(sudo\s+)?(ba|z)?sh\b/i,
  /\bsudo\b/i,
  /\bmkfs\b|\bdd\s+if=|>\s*\/dev\/(sd|nvme|disk)/i,
  /\bgcloud\b[^\n]{0,500}\b(delete|destroy)\b/i,
  /\baws\b[^\n]{0,500}\b(delete|terminate|rm\b)/i,
  /\bbq\s+(rm|rmdir)\b/i,
  /\bchmod\s+-R\b|\bchown\s+-R\b/i,
  /--no-verify\b/,
  /\b(npm|pnpm|yarn)\s+publish\b|\bcargo\s+publish\b|\btwine\s+upload\b/i,
  /\bgh\s+(repo\s+delete|release\s+delete|secret\s+set)\b/i,
];

const MEDIUM = [
  /\bgit\s+push\b/i,
  /\bcurl\b[^\n]{0,500}(-X\s*(POST|PUT|PATCH|DELETE)|\s-d\b|--data)/i,
  /\bdocker\s+(push|rm|rmi|system\s+prune|run)\b/i,
  /\b(npm|pnpm|yarn|pip|pip3|brew|apt|apt-get|gem|cargo)\s+(i|install|add|remove|uninstall)\b/i,
  /\bprod(uction)?\b/i,
  /\b(\.env|id_rsa|credentials|secrets?)\b/i,
];

const BASH_LIKE = new Set(['bash', 'sh']);

export function classify(action) {
  const text = [action.command, action.detail].filter(Boolean).join('\n');
  if (!text) return 'low';
  if (BASH_LIKE.has(action.kind) || action.kind === 'other' || action.kind === 'tool') {
    if (HIGH.some((re) => re.test(text))) return 'high';
    if (MEDIUM.some((re) => re.test(text))) return 'medium';
  }
  if (action.kind === 'patch' && /\.(env|pem|key)\b|\/\.ssh\/|\/\.aws\//i.test(text)) return 'high';
  return 'low';
}
