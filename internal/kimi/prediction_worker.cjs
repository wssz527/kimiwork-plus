// This process owns only its temporary home. It never receives the source
// session path, original session id, or permission to resume the user's session.
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { randomUUID } = require('node:crypto');
const { createInterface } = require('node:readline');
const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
const predictionId = randomUUID();
let active, stopped = false, stage = 'input';
lines.once('close', () => {
  stopped = true;
  active?.cancel(predictionId, 'cancelled');
});

async function run() {
  const input = lines[Symbol.asyncIterator]();
  const first = await input.next();
  if (first.done || stopped) return null;
  const p = JSON.parse(first.value);
  const homeDir = path.resolve('home');
  const configPath = path.join(homeDir, 'config.toml');
  fs.mkdirSync(homeDir, { mode: 0o700 });
  fs.writeFileSync(configPath, p.config, { mode: 0o600, flag: 'wx' });
  stage = 'import';
  const { createKernelClient, appendKernelSessionRecord, flushKernelSessionRecords } =
    await import(pathToFileURL(p.kernel).href);
  if (stopped) return null;
  stage = 'client';
  // This value arrives over stdin, never in argv, an inherited environment or TOML.
  process.env.KWP_PREDICTION_KEY = p.key;
  const client = createKernelClient({
    homeDir, configPath,
    identity: { productName: 'kimi-code-cli', platform: 'kimi-code-cli', version: p.version },
  });
  try {
    await client.modelReady;
    stage = 'create';
    const { id } = await client.createSession({ workDir: process.cwd(), model: p.model, thinking: p.thinking });
    stage = 'bind';
    // Work resolves preferences such as "on" to a model-specific effort at bind time.
    const bound = await client.getStatus(id);
    if (bound.model !== p.model || bound.planMode || (p.thinking && !bound.thinkingEffort)) throw new Error();
    stage = 'replay';
    for (const record of p.records) {
      if (stopped) return null;
      await appendKernelSessionRecord(client, id, record);
    }
    await flushKernelSessionRecords(client, id);
    await client.closeSession(id);
    stage = 'resume';
    if (stopped || (await client.resumeSession({ id })).id !== id) throw new Error();
    await client.checkSessionFreshness(id);
    stage = 'status';
    const status = await client.getStatus(id);
    if (status.model !== p.model || status.planMode || status.thinkingEffort !== bound.thinkingEffort) throw new Error();
    stage = 'service';
    const session = [...client.app.instantiation._children].find(child => child.debugLabel === id);
    let token;
    session._services.forEach(key => {
      if (String(key) === 'sessionPromptPredictionService') token = key;
    });
    if (!token || stopped) throw new Error();
    const service = client.requireLiveSession(id).accessor.get(token);
    if (typeof service.cancel !== 'function' || typeof service.predict !== 'function') throw new Error();
    // Require a fresh host-side account, source, and model check before billing.
    process.stdout.write('ready\n');
    const permission = await input.next();
    if (stopped || permission.value !== 'start') return null;
    stage = 'predict';
    active = service;
    return await service.predict({ predictionId, expectedTurnId: p.turn });
  } finally {
    active = undefined;
    delete process.env.KWP_PREDICTION_KEY;
    await client.close();
  }
}
function fail(err) {
  const probing = stage === 'client' || stage === 'create';
  const failure = probing && err?.code === 'shell.git_bash_not_found' ? 'shell_missing' : stage;
  process.stdout.write(failure + '\n', () => process.exit(1));
}
// The host probe runs concurrently with modelReady and can reject first.
process.once('unhandledRejection', fail);
run().then(
  text => process.stdout.write(JSON.stringify(stopped ? null : text) + '\n', () => process.exit(0)),
  fail,
);
