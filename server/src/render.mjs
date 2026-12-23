const T = {
  zh: {
    risk: { low: '低风险', medium: '中风险', high: '高风险' },
    icon: { low: '🟢', medium: '🟡', high: '🔴' },
    type: { choice: '请选择', text: '请输入', notify: '通知', approval: '' },
    reminder: '仍在等待你的决定',
    pendingTitle: 'Unstick',
    pendingBody: '有新的请求，点开查看',
    highHint: '🔒 高风险：可直接拒绝；批准要在 iPhone 上用 Face ID',
    approve: '批准',
    deny: '拒绝',
    resolved: {
      accept: '已批准 ✓',
      decline: '已拒绝 ✗',
      defer: '已稍后处理',
      answeredChoice: '已回答 ✓',
      expired: '已过期，agent 已回到本地提示',
      answered_locally: '已在电脑上处理',
      session_ended: '会话已结束',
      agent_gone: 'agent 已断开',
      replaced: '已被新请求替换',
      generic: '已撤回',
    },
    more: (n) => `…还有 ${n} 项`,
  },
  en: {
    risk: { low: 'Low risk', medium: 'Medium risk', high: 'High risk' },
    icon: { low: '🟢', medium: '🟡', high: '🔴' },
    type: { choice: 'Choose', text: 'Reply', notify: 'Notice', approval: '' },
    reminder: 'Still waiting for you',
    pendingTitle: 'Unstick',
    pendingBody: 'New request — open to view',
    highHint: '🔒 High risk: you can deny here; approving needs the iPhone app and Face ID',
    approve: 'Approve',
    deny: 'Deny',
    resolved: {
      accept: 'Approved ✓',
      decline: 'Denied ✗',
      defer: 'Postponed',
      answeredChoice: 'Answered ✓',
      expired: 'Expired — the agent fell back to its local prompt',
      answered_locally: 'Handled on the computer',
      session_ended: 'Session ended',
      agent_gone: 'Agent disconnected',
      replaced: 'Replaced by a newer request',
      generic: 'Withdrawn',
    },
    more: (n) => `…and ${n} more`,
  },
};

export const strings = (lang) => T[lang] ?? T.zh;

const clip = (s, n) => (s && s.length > n ? `${s.slice(0, n - 1)}…` : (s ?? ''));
const one = (s, n) => clip(String(s ?? '').replace(/\s+/g, ' ').trim(), n);

/** What the human sees. Built from the structured ask (device view), never from raw agent text. */
export function renderAsk(ask, lang = 'zh', { reminder = false } = {}) {
  const t = strings(lang);
  const who = ask.origin?.key_name ?? 'agent';
  const head = ask.type === 'approval' ? `${t.icon[ask.risk]} ${who} · ${t.risk[ask.risk]}` : `${t.icon[ask.risk] ?? ''} ${who} · ${t.type[ask.type]}`.trim();
  let body = '';
  if (ask.type === 'approval') {
    const a = ask.action ?? {};
    const what = a.command ?? a.detail ?? a.tool ?? '';
    body = one(what, 280) + (a.cwd ? `\n📁 ${one(a.cwd, 80)}` : '');
  } else if (ask.type === 'choice') {
    const labels = (ask.options ?? []).map((o) => o.label);
    body = [ask.body && one(ask.body, 160), labels.slice(0, 4).join(' / ') + (labels.length > 4 ? ` ${t.more(labels.length - 4)}` : '')].filter(Boolean).join('\n');
  } else {
    body = one(ask.body ?? '', 280);
  }
  return {
    title: `${head}  #${ask.binding_code}`,
    subtitle: reminder ? t.reminder : one(ask.title, 120),
    body,
  };
}

/** The quiet replacement for a notification that no longer needs attention. */
export function renderResolved(ask, lang = 'zh') {
  const t = strings(lang).resolved;
  let line;
  if (ask.status === 'answered') {
    const act = ask.answer?.action;
    line = ask.type === 'approval' || act === 'defer' ? (t[act] ?? t.generic) : t.answeredChoice;
  } else if (ask.status === 'expired') line = t.expired;
  else if (ask.status === 'superseded') line = t.replaced;
  else line = t[ask.status_reason] ?? t.generic;
  return { title: line, body: `${ask.origin?.key_name ?? 'agent'} · ${one(ask.title, 100)}` };
}
