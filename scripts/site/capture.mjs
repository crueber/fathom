#!/usr/bin/env node
// Captures clean 1440x900 @2x HiDPI PNG screenshots of the seeded Fathom demo
// app plus the 1200x630 OpenGraph card into a target scratch directory.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(__dirname, '../..');
const OUT_DIR = path.resolve(process.argv[2] || path.join(ROOT, 'dist', 'raw-shots'));
const OG_OUT = path.resolve(process.argv[3] || path.join(ROOT, 'site', 'img', 'og.png'));

fs.mkdirSync(OUT_DIR, { recursive: true });
fs.mkdirSync(path.dirname(OG_OUT), { recursive: true });

function findFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const port = srv.address().port;
      srv.close(() => resolve(port));
    });
  });
}

function waitLine(proc) {
  return new Promise((resolve, reject) => {
    let buf = '';
    const onData = (chunk) => {
      buf += chunk.toString('utf8');
      const nl = buf.indexOf('\n');
      if (nl >= 0) {
        cleanup();
        resolve(buf.slice(0, nl).trim());
      }
    };
    const onErr = (err) => { cleanup(); reject(err); };
    const onExit = (code) => { cleanup(); reject(new Error(`demo_server exited ${code}: ${buf}`)); };
    const cleanup = () => {
      proc.stdout.off('data', onData);
      proc.off('error', onErr);
      proc.off('exit', onExit);
    };
    proc.stdout.on('data', onData);
    proc.on('error', onErr);
    proc.on('exit', onExit);
  });
}

async function waitHTTP(url, timeoutMs = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const res = await fetch(url);
      if (res.ok) return await res.json();
    } catch {}
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error(`Timed out waiting for ${url}`);
}

class CDPClient {
  constructor(wsUrl) {
    this.wsUrl = wsUrl;
    this.nextId = 1;
    this.pending = new Map();
    this.waiters = [];
  }
  async connect() {
    this.ws = new WebSocket(this.wsUrl);
    await new Promise((res, rej) => {
      this.ws.addEventListener('open', res, { once: true });
      this.ws.addEventListener('error', rej, { once: true });
    });
    this.ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(ev.data.toString());
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(`${msg.error.message} (${msg.error.code})`));
        else resolve(msg.result);
      } else if (msg.method) {
        this.waiters = this.waiters.filter((w) => !w(msg));
      }
    });
  }
  send(method, params = {}, sessionId = undefined) {
    const id = this.nextId++;
    const payload = { id, method, params };
    if (sessionId) payload.sessionId = sessionId;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify(payload));
    });
  }
  waitEvent(method, sessionId, timeoutMs = 15000) {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.waiters = this.waiters.filter((f) => f !== handler);
        reject(new Error(`Timeout waiting for ${method}`));
      }, timeoutMs);
      const handler = (msg) => {
        if (msg.method === method && (!sessionId || msg.sessionId === sessionId)) {
          clearTimeout(timer);
          resolve(msg.params);
          return true;
        }
        return false;
      };
      this.waiters.push(handler);
    });
  }
  close() {
    try { this.ws?.close(); } catch {}
  }
}

const obscuraBin = process.env.OBSCURA_BIN || 'obscura';
const cdpPort = await findFreePort();

const demo = spawn('go', ['run', './scripts/site/demo_server.go'], {
  cwd: ROOT,
  stdio: ['ignore', 'pipe', 'inherit'],
});

const obscura = spawn(obscuraBin, ['--allow-private-network', 'serve', '-p', String(cdpPort)], {
  stdio: ['ignore', 'ignore', 'inherit'],
});

let cdp;
let exitCode = 0;
try {
  const [infoLine, ver] = await Promise.all([
    waitLine(demo),
    waitHTTP(`http://127.0.0.1:${cdpPort}/json/version`),
  ]);
  const info = JSON.parse(infoLine);

  cdp = new CDPClient(ver.webSocketDebuggerUrl);
  await cdp.connect();

  const { targetId } = await cdp.send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await cdp.send('Target.attachToTarget', { targetId, flatten: true });
  await cdp.send('Page.enable', {}, sessionId);
  await cdp.send('Runtime.enable', {}, sessionId);

  // 1. Capture live Fathom Observatory screenshots at 1440x900 @2x HiDPI
  await cdp.send('Emulation.setDeviceMetricsOverride', {
    width: 1440,
    height: 900,
    deviceScaleFactor: 2,
    mobile: false,
  }, sessionId);

  const views = [
    { name: 'overview', path: `/websites/${info.siteID}?range=30d&compare=prev` },
    { name: 'realtime', path: `/websites/${info.siteID}/realtime` },
    { name: 'reports', path: `/websites/${info.siteID}/reports?report=funnels&range=30d` },
    { name: 'heatmaps', path: `/websites/${info.siteID}/heatmaps?range=30d&mode=click` },
    { name: 'errors', path: `/websites/${info.siteID}/errors?range=30d` },
    { name: 'dashboard', path: `/dashboard?range=30d` },
  ];

  for (const theme of ['dark', 'light']) {
    for (const v of views) {
      const url = `${info.baseURL}/__demo_login?theme=${theme}&next=${encodeURIComponent(v.path)}`;
      const loaded = cdp.waitEvent('Page.loadEventFired', sessionId, 15000);
      await cdp.send('Page.navigate', { url }, sessionId);
      await loaded;
      await cdp.send('Runtime.evaluate', {
        expression: `new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(r, 250))))`,
        awaitPromise: true,
      }, sessionId);
      const { data } = await cdp.send('Page.captureScreenshot', { format: 'png' }, sessionId);
      const outPath = path.join(OUT_DIR, `${v.name}-${theme}.png`);
      fs.writeFileSync(outPath, Buffer.from(data, 'base64'));
      console.log('captured:', path.relative(ROOT, outPath));
    }
  }

  // 2. Render 1200x630 OpenGraph card directly via the same browser engine
  await cdp.send('Emulation.setDeviceMetricsOverride', {
    width: 1200,
    height: 630,
    deviceScaleFactor: 1,
    mobile: false,
  }, sessionId);
  const ogUrl = pathToFileURL(path.join(__dirname, 'og-card.html')).href;
  const ogLoaded = cdp.waitEvent('Page.loadEventFired', sessionId, 15000);
  await cdp.send('Page.navigate', { url: ogUrl }, sessionId);
  await ogLoaded;
  await cdp.send('Runtime.evaluate', {
    expression: `new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`,
    awaitPromise: true,
  }, sessionId);
  const { data: ogData } = await cdp.send('Page.captureScreenshot', { format: 'png' }, sessionId);
  fs.writeFileSync(OG_OUT, Buffer.from(ogData, 'base64'));
  console.log('captured:', path.relative(ROOT, OG_OUT));
} catch (err) {
  console.error(err);
  exitCode = 1;
} finally {
  cdp?.close();
  demo.kill('SIGTERM');
  obscura.kill('SIGTERM');
  process.exit(exitCode);
}
