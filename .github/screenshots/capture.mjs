// Runs the real service against a stand-in for Penpot's API and captures its panel.
//
//   go build -o /tmp/penpot-git ./cmd/penpot-git
//   node .github/screenshots/capture.mjs /tmp/penpot-git /tmp/shots
//
// Needs Git, and Playwright installed where you run it. Frame the result with actuallyreadme.
import { execFileSync, spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { crc32 } from 'node:zlib';

const { chromium } = createRequire(join(process.cwd(), 'noop.js'))('playwright');
const [binary, out] = process.argv.slice(2).map((p) => resolve(p));
const work = mkdtempSync(join(tmpdir(), 'shots-'));
const file = (name, body) => (writeFileSync(join(work, name), body), join(work, name));
const git = (dir, env, ...args) => execFileSync('git', ['-C', dir, ...args], { env: { ...process.env, ...env } });

// A minimal uncompressed zip.
function zip(entries) {
    const local = [];
    const central = [];
    let offset = 0;
    for (const [name, text] of Object.entries(entries)) {
        const n = Buffer.from(name);
        const body = Buffer.from(text);
        const head = Buffer.alloc(26);
        head.writeUInt16LE(20, 0);
        head.writeUInt32LE(crc32(body), 10);
        head.writeUInt32LE(body.length, 14);
        head.writeUInt32LE(body.length, 18);
        head.writeUInt16LE(n.length, 22);
        local.push(Buffer.from('PK\x03\x04'), head, n, body);
        const dir = Buffer.alloc(46);
        dir.write('PK\x01\x02');
        dir.writeUInt16LE(20, 4);
        head.copy(dir, 6, 0, 26);
        dir.writeUInt32LE(offset, 42);
        central.push(dir, n);
        offset += 30 + n.length + body.length;
    }
    const directory = Buffer.concat(central);
    const end = Buffer.alloc(22);
    end.write('PK\x05\x06');
    end.writeUInt16LE(Object.keys(entries).length, 8);
    end.writeUInt16LE(Object.keys(entries).length, 10);
    end.writeUInt32LE(directory.length, 12);
    end.writeUInt32LE(offset, 16);
    return Buffer.concat([...local, directory, end]);
}

const names = ['Store website', 'Checkout', 'Order emails', 'Brand library'];
const id = (i) => `aaaaaaaa-0000-0000-0000-00000000000${i + 1}`;
let color = '#1D4ED8';
const penpot = createServer((req, res) => {
    const url = req.url;
    if (url.endsWith('get-all-projects')) res.end('[{"id":"p","name":"Storefront","teamName":"Northwind Supply"}]');
    else if (url.endsWith('get-project-files')) res.end(JSON.stringify(names.map((name, i) => ({ id: id(i), name, revn: 1 }))));
    else if (url.endsWith('export-binfile')) {
        let body = '';
        req.on('data', (d) => (body += d)).on('end', () => res.end(`event: end\ndata: "https://penpot/assets/by-id/${JSON.parse(body).fileId}"\n\n`));
    } else {
        const shape = { name: 'Buy button', type: 'rect', fills: [{ fillColor: color, fillOpacity: 1 }] };
        res.end(zip({ 'manifest.json': '{"version":1}', 'files/page/button.json': JSON.stringify(shape) }));
    }
});
await new Promise((r) => penpot.listen(19001, '127.0.0.1', r));

const remote = join(work, 'remote.git');
execFileSync('git', ['init', '-q', '--bare', '-b', 'main', remote]);
const env = {
    ...process.env,
    DATA_DIR: join(work, 'data'),
    PENPOT_URL: 'http://127.0.0.1:19001',
    PENPOT_TOKEN_FILE: file('token', 'demo-token'),
    PANEL_URL: 'http://localhost:19090',
    PANEL_PASSWORD_FILE: file('password', 'demo panel password'),
    GIT_REMOTE: `file://${remote.replaceAll('\\', '/').replace(/^([A-Za-z]:)/, '/$1')}`,
    LISTEN: '127.0.0.1:19090',
    SCHEDULE: '03:00',
};
mkdirSync(env.DATA_DIR);

// Earlier syncs, made by the tool and then dated so the history looks lived in.
const history = [
    ['Add the first storefront pages', 96, '#111827'],
    ['Update 4 designs', 69, '#374151'],
    ['Use the new brand blue', 45, '#2563EB'],
    ['Larger buy button on product pages', 21, '#1E40AF'],
];
const repository = join(env.DATA_DIR, 'repository');
for (const [message, hours, value] of history) {
    color = value;
    await new Promise((done, fail) => spawn(binary, ['sync', message], { env, stdio: 'inherit' }).on('exit', (c) => (c ? fail(new Error(`sync ${c}`)) : done())));
    const date = new Date(Date.now() - hours * 3600e3).toISOString();
    git(repository, { GIT_COMMITTER_DATE: date, GIT_AUTHOR_DATE: date }, '-c', 'user.name=penpot-git', '-c', 'user.email=penpot-git@localhost', 'commit', '-q', '--amend', '--no-edit', `--date=${date}`);
    git(repository, {}, 'push', '-q', '--force', remote, 'HEAD:main');
}
color = '#1D4ED8';

const service = spawn(binary, ['serve'], { env, stdio: 'inherit' });
const browser = await chromium.launch();
try {
    for (let i = 0; i < 50; i++) {
        if (await fetch('http://127.0.0.1:19090/healthz').catch(() => null)) break;
        await new Promise((r) => setTimeout(r, 200));
    }
    mkdirSync(out, { recursive: true });
    let ran = false;
    for (const theme of ['light', 'dark']) {
        const page = await browser.newPage({ viewport: { width: 720, height: 600 }, deviceScaleFactor: 4, colorScheme: theme });
        await page.goto(`http://localhost:19090/?theme=${theme}`);
        await page.fill('#password', 'demo panel password');
        await page.click('#sign-in button');
        await page.waitForSelector('#items li');
        if (!ran) {
            await page.fill('#message', 'Match the buy button to the brand library');
            await page.click('#action');
            await page.waitForSelector('#state .ok', { timeout: 30000 });
            ran = true;
        }
        await page.waitForSelector('#state .ok');
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: join(out, `panel-${theme}.png`), animations: 'disabled', caret: 'hide' });
        await page.close();
    }
    console.log(git(repository, {}, 'show', '--format=', '-U3', 'HEAD', '--', 'designs/northwind-supply/storefront/checkout--' + id(1)).toString());
} finally {
    await browser.close();
    service.kill();
    penpot.close();
}
