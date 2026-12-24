// Sample asks for the app's "send a test request" (POST /v1/test-request). They go through the same validation, storage and push
// path as a real agent's ask, so what the person tries (notification buttons, Watch, AirPods read-out, the in-app list) is the
// real thing. Nothing is ever run: an approval here only records the answer.

export const TEST_SENDER_NAME = 'Unstick test';
export const TEST_TYPES = ['approval', 'choice', 'text'];

const TEXT = {
  en: {
    approval: {
      title: 'Test request from Unstick',
      body: 'This is a sample request. Approve or deny it; nothing will run.',
      detail: 'Sample request sent from the Unstick app. Nothing will run.',
    },
    choice: {
      title: 'Test question: which one would you pick?',
      body: 'This is a sample question. Pick any option; nothing will happen.',
      options: ['Option A', 'Option B', 'Option C'],
    },
    text: {
      title: 'Test question: type a short reply',
      body: 'This is a sample question. Type anything; nothing will happen.',
    },
  },
  zh: {
    approval: {
      title: 'Unstick 测试请求',
      body: '这是一条示例请求。批准或拒绝都可以，不会执行任何操作。',
      detail: '由 Unstick App 发出的示例请求，不会执行任何操作。',
    },
    choice: {
      title: '测试问题：你会选哪一个？',
      body: '这是一条示例问题。随便选一个，不会发生任何事。',
      options: ['选项 A', '选项 B', '选项 C'],
    },
    text: {
      title: '测试问题：随便回复几个字',
      body: '这是一条示例问题。随便输入什么，不会发生任何事。',
    },
  },
};

/** "en", "en-US", "zh-Hans"… → "en" | "zh"; anything else (or nothing) → undefined, so the caller falls back to the hub's language. */
export function sampleLanguage(tag) {
  if (typeof tag !== 'string') return undefined;
  const base = tag.trim().toLowerCase().split(/[-_]/)[0];
  return base === 'en' || base === 'zh' ? base : undefined;
}

/** The body of an ask for validateAsk(). Returns null for a type that is not a test type. */
export function testRequestBody(type = 'approval', lang = 'zh') {
  if (!TEST_TYPES.includes(type)) return null;
  const t = (TEXT[lang] ?? TEXT.zh)[type];
  const common = { type, title: t.title, body: t.body, source: 'api', risk: 'low', mode: 'async', ttl_sec: 600 };
  if (type === 'approval') return { ...common, action: { kind: 'other', detail: t.detail } };
  if (type === 'choice') return { ...common, options: t.options.map((label, i) => ({ id: `opt${i + 1}`, label })) };
  return { ...common, text: { max_len: 80 } };
}
