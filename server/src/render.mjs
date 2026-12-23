const T = {
  zh: {
    risk: { low: '低风险', medium: '中风险', high: '高风险' },
    icon: { low: '🟢', medium: '🟡', high: '🔴' },
    type: { choice: '请选择', text: '请输入', notify: '通知', approval: '' },
    reminder: '仍在等待你的决定',
    pendingTitle: 'Unstick',
    pendingBody: '有新的请求，点开查看',
    highHint: '批准要在 iPhone 上用 Face ID；这里可直接拒绝',
    colon: '：',
    inDir: (d) => `在 ${d} 目录`,
    // What to say to Siri; shown only to people who asked to be read to (the "announce" preference). The phrases are the
    // app's Siri shortcuts (ios/App/Intents), so keep them in step.
    hint: {
      approvalLow: '要回复吗？对 Siri 说「批准 Unstick」或「拒绝 Unstick」。',
      approvalMedium: '要回复吗？对 Siri 说「拒绝 Unstick」；批准要在手机上。',
      approvalHigh: '要拒绝吗？对 Siri 说「拒绝 Unstick」。',
      text: '要回复吗？对 Siri 说「回答 Unstick」。',
      choice: '要回复吗？对 Siri 说「选择 Unstick」。',
    },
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
    highHint: 'Approve on the iPhone with Face ID; you can deny here',
    colon: ': ',
    inDir: (d) => `in ${d}`,
    hint: {
      approvalLow: 'Reply? Tell Siri "Approve Unstick" or "Deny Unstick".',
      approvalMedium: 'Reply? Tell Siri "Deny Unstick"; approving needs the phone.',
      approvalHigh: 'Deny? Tell Siri "Deny Unstick".',
      text: 'Reply? Tell Siri "Answer Unstick".',
      choice: 'Reply? Tell Siri "Choose Unstick".',
    },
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

const lastDir = (p) => String(p ?? '').split(/[\\/]+/).filter(Boolean).pop() ?? '';

function spokenHint(ask, t) {
  if (ask.type === 'approval') return ask.risk === 'low' ? t.hint.approvalLow : ask.risk === 'high' ? t.hint.approvalHigh : t.hint.approvalMedium;
  if (ask.type === 'text') return ask.risk === 'high' ? '' : t.hint.text;
  if (ask.type === 'choice') return ask.risk === 'low' && ask.spec?.multi !== true && (ask.options?.length ?? 0) >= 2 ? t.hint.choice : '';
  return '';
}

/**
 * The text of a request notification on the phone and Watch. It is also what Siri reads out on AirPods, so it is written to be
 * HEARD first and seen second: what is being asked comes first (a warning word first when it is not low risk), who/how risky/the
 * code second, details last and short. No emoji (Siri says "green circle"), no full paths (only the last folder), and the
 * command is left out when the title already says it. `announce` adds one closing line telling the human what to say to Siri.
 */
export function renderAlert(ask, lang = 'zh', { reminder = false, announce = false } = {}) {
  const t = strings(lang);
  const who = ask.origin?.key_name ?? 'agent';
  const shownTitle = one(ask.title, 60);
  let title = shownTitle;
  if (ask.type === 'approval' && ask.risk !== 'low') title = `${t.risk[ask.risk] ?? ''}${t.colon}${title}`;
  if (reminder) title = `${t.reminder}${t.colon}${title}`;
  const kind = ask.type === 'approval' ? (t.risk[ask.risk] ?? '') : (t.type[ask.type] ?? '');
  const lines = [];
  if (ask.type === 'approval') {
    const a = ask.action ?? {};
    const raw = a.command ?? a.detail ?? a.tool ?? '';
    const what = one(raw, 140);
    if (what && !shownTitle.includes(one(raw, 100000))) lines.push(what);
    const dir = lastDir(a.cwd);
    if (dir) lines.push(t.inDir(one(dir, 40)));
    if (ask.risk === 'high') lines.push(t.highHint);
  } else if (ask.type === 'choice') {
    const labels = (ask.options ?? []).map((o) => o.label);
    if (ask.body) lines.push(one(ask.body, 120));
    lines.push(labels.slice(0, 4).join(' / ') + (labels.length > 4 ? ` ${t.more(labels.length - 4)}` : ''));
  } else if (ask.body) {
    lines.push(one(ask.body, 160));
  }
  if (announce) {
    const hint = spokenHint(ask, t);
    if (hint) lines.push(hint);
  }
  return { title, subtitle: `${who} · ${kind}  #${ask.binding_code}`, body: lines.filter(Boolean).join('\n') };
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
