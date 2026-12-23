import assert from 'node:assert/strict';
import { PersonaGenerator } from './src/core/persona/persona-generator.ts';
import { StorageAdapter, createScopedStorageAdapter } from './src/core/storage/adapter.ts';
import { LocalStorageBackend } from './src/core/storage/local-backend.ts';
import { extractionDelayMs } from './src/core/extraction-window.ts';
import { sceneInputBatch } from './src/core/scene/incremental-tools.ts';
import { createExtractionFetch } from './extraction-failover.mjs';

assert(extractionDelayMs(0, Date.parse('2026-12-01T02:00:00Z')) > 0);
assert.equal(extractionDelayMs(0, Date.parse('2026-12-01T04:00:00Z')), 0);

const base = new StorageAdapter(new LocalStorageBackend('/tmp/fixtures'));
for (const id of ['alice', 'bob']) {
  const storage = createScopedStorageAdapter(base, 'profiles/' + id);
  const records = [{id:'1', content:'shared fixture'}];
  const batch = await sceneInputBatch(storage, records);
  assert.equal(batch.pending.length, 1);
  await batch.commit();
  assert.equal((await sceneInputBatch(storage, records)).pending.length, 0);
  assert.equal((await sceneInputBatch(storage, [{id:'1', content:'changed'}])).pending.length, 1);

  await storage.writeFile('.metadata/scene_index.json', JSON.stringify([{filename:'a.md'}]));
  await storage.writeFile('scene_blocks/a.md', '甲乙🌱'.repeat(40000));
  let calls = 0, first;
  const runner = {async run({prompt, systemPrompt, taskId, enableTools}) {
    assert.equal(enableTools, false);
    assert(Buffer.byteLength(prompt + systemPrompt) <= 114000);
    assert(!prompt.includes('�'));
    if (taskId === 'persona-generation') {
      assert(prompt.includes(id));
      assert(!prompt.includes(id === 'alice' ? 'bob' : 'alice'));
      return '# User Narrative Profile\n' + id;
    }
    calls++;
    if (calls === 1) first = prompt;
    if (calls > 1) assert.notEqual(prompt, first);
    if (calls === 2) throw Error('offline');
    if (calls === 3) throw Error('Prompt exceeds max length');
    if (calls === 4) throw Error('Truncated L3 output');
    return id;
  }};
  const generate = () => new PersonaGenerator({dataDir:'/tmp/' + id, config:{}, storage,
    llmRunner:runner}).generateLocalPersona();
  await assert.rejects(generate, /offline/);
  assert.equal(await storage.readFile('persona.md'), null);
  assert.equal(await generate(), 'generated');
  assert((await storage.readFile('persona.md')).includes(id));
  assert(calls >= 5);
}

const url = 'https://offline.invalid';
const models = [];
const send = createExtractionFetch(async req => {
  assert(!req.headers.has('x-local-persona-budget'));
  const body = await req.json();
  models.push(body.model);
  if (models.length === 1) assert.equal(body.thinking.type, 'disabled');
  if (body.model === 'backup') return Response.json({choices:[{}]});
  return Response.json({error:{message:'Prompt exceeds max length'}}, {status:400});
}, {baseUrl:url, primaryModel:'deepseek-v4-flash', fallbackModel:'backup',
  primaryTimeoutMs:1000, fallbackTimeoutMs:1000}, () => {});
const invoke = headers => send(url+'/chat/completions', {method:'POST', headers,
  body:JSON.stringify({model:'deepseek-v4-flash'})});
assert.equal((await invoke({'x-local-persona-budget':'text'})).status, 400);
assert.equal((await invoke({})).status, 200);
assert.deepEqual(models, ['deepseek-v4-flash','deepseek-v4-flash','backup']);
console.log('PASS extraction window, incremental ledger, isolation, resume, splitting, failover');
