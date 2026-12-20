#!/usr/bin/env node
// A local OpenAI-compatible model whose answer is long: LINES_N paragraphs,
// "pi NNNN word word ...", streamed a few at a time, so a real pi's session
// gets a long inline history (real-pi.sh). Shaped as scripts/pi-test's
// fake-model.mjs; it says the same answer to every prompt.
import * as http from 'node:http';

const PORT = Number(process.env.FAKE_MODEL_PORT ?? 8099);
const N = Number(process.env.LINES_N ?? 400);
const WORDS = 'the agent read the file and found that the function returns early when the buffer is empty'.split(' ');
const lines = [];
for (let i = 1; i <= N; i++) {
  const w = [];
  for (let j = 0; j < 9; j++) w.push(WORDS[(i * 7 + j * 3) % WORDS.length]);
  lines.push(`pi ${String(i).padStart(4, '0')} ${w.join(' ')}`);
}
const sse = (res, o) => res.write(`data: ${JSON.stringify(o)}\n\n`);
function answer(res) {
  res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache', connection: 'keep-alive' });
  const base = { id: `chatcmpl-${Date.now()}`, object: 'chat.completion.chunk', created: Math.floor(Date.now() / 1000), model: 'fake-1' };
  sse(res, { ...base, choices: [{ index: 0, delta: { role: 'assistant' }, finish_reason: null }] });
  let i = 0;
  const tick = setInterval(() => {
    if (i < lines.length) {
      sse(res, { ...base, choices: [{ index: 0, delta: { content: lines.slice(i, i + 25).map(l => l + '\n\n').join('') }, finish_reason: null }] });
      i += 25;
      return;
    }
    clearInterval(tick);
    sse(res, { ...base, choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] });
    sse(res, { ...base, choices: [], usage: { prompt_tokens: 10, completion_tokens: N * 10, total_tokens: 10 + N * 10 } });
    res.write('data: [DONE]\n\n');
    res.end();
  }, 40);
}
http.createServer((req, res) => {
  if (req.method === 'GET' && req.url.startsWith('/v1/models')) {
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ data: [{ id: 'fake-1', name: 'Fake 1' }] }));
    return;
  }
  if (!(req.method === 'POST' && req.url.startsWith('/v1/chat/completions'))) { res.writeHead(404).end(); return; }
  req.resume();
  req.on('end', () => answer(res));
}).listen(PORT, '127.0.0.1');
