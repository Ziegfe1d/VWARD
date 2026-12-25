// The sudo emulator crawls run before these non-root checks in CI. Don't inherit
// their Chrome/Crashpad directories. No alternate binary, network or test fallback.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

async function withPanelBrowser(check) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'vward-chromium-'));
  let browser;
  try {
    const make = d => {
      const dir = path.join(root, d);
      fs.mkdirSync(dir, {mode: 0o700});
      return dir;
    };
    const home = make('home'), config = make('config'), cache = make('cache');
    const runtime = make('run'), tmp = make('tmp');
    const env = {...process.env, HOME: home, XDG_CONFIG_HOME: config, CHROME_CONFIG_HOME: config,
      XDG_CACHE_HOME: cache, XDG_RUNTIME_DIR: runtime, TMPDIR: tmp};
    browser = await chromium.launch({executablePath: process.env.CHROMIUM || process.env.VWARD_CHROMIUM || '/usr/bin/chromium',
      headless: true, env});
    return await check(browser);
  } finally {
    try { if (browser) await browser.close(); }
    finally { fs.rmSync(root, {recursive: true, force: true}); }
  }
}
module.exports = {withPanelBrowser};
