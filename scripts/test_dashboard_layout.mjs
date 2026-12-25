import { chromium } from 'playwright';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const dashboardPath = path.resolve('internal/signaling/web/dashboard.html');
if (!fs.existsSync(dashboardPath)) {
  console.error('dashboard.html not found:', dashboardPath);
  process.exit(1);
}
const desktopWebPath = path.resolve('internal/server/web/index.html');
if (!fs.existsSync(desktopWebPath)) {
  console.error('desktop web index.html not found:', desktopWebPath);
  process.exit(1);
}

const viewports = [
  { name: '1920x1080', width: 1920, height: 1080 },
  { name: '1366x768', width: 1366, height: 768 },
  { name: '1280x720', width: 1280, height: 720 },
];

let browser;
for (const opts of [{ channel: 'msedge', headless: true }, { channel: 'chrome', headless: true }, { headless: true }]) {
  try {
    browser = await chromium.launch(opts);
    break;
  } catch {}
}
if (!browser) {
  console.error('Could not launch Edge, Chrome, or Chromium for layout tests.');
  process.exit(1);
}
let failed = false;

try {
  for (const vp of viewports) {
    const page = await browser.newPage({ viewport: { width: vp.width, height: vp.height } });
    await page.goto(pathToFileURL(dashboardPath).href, { waitUntil: 'domcontentloaded' });

    // 1. Check main dashboard has no horizontal overflow
    const dashOverflow = await page.evaluate(() => {
      return {
        scrollW: document.documentElement.scrollWidth,
        clientW: document.documentElement.clientWidth,
      };
    });
    if (dashOverflow.scrollW > dashOverflow.clientW + 2) {
      console.error(`[FAIL] ${vp.name} Dashboard overflow: scrollWidth=${dashOverflow.scrollW} > clientWidth=${dashOverflow.clientW}`);
      failed = true;
    }

    // 2. Open Web Viewer & show dock toolbar, then verify zero clipping
    await page.evaluate(() => {
      const overlay = document.getElementById('auth-overlay');
      if (overlay) overlay.style.display = 'none';
      const viewer = document.getElementById('web-viewer-container');
      if (viewer) viewer.style.display = 'flex';
      const dock = document.getElementById('web-viewer-toolbar');
      if (dock) dock.classList.add('dock-visible');
      const monPills = document.getElementById('web-viewer-mon-pills');
      if (monPills) monPills.style.display = 'inline-flex';
    });
    await page.waitForTimeout(150);

    const dockCheck = await page.evaluate(() => {
      const dock = document.getElementById('web-viewer-toolbar');
      const exitBtn = dock ? dock.querySelector('.btn-kill') : null;
      const dRect = dock ? dock.getBoundingClientRect() : null;
      const eRect = exitBtn ? exitBtn.getBoundingClientRect() : null;
      return {
        vw: window.innerWidth,
        dockWidth: dRect ? Math.round(dRect.width) : 0,
        dockLeft: dRect ? Math.round(dRect.left) : -1,
        dockRight: dRect ? Math.round(dRect.right) : 99999,
        dockScrollW: dock ? dock.scrollWidth : 0,
        dockClientW: dock ? dock.clientWidth : 0,
        exitRight: eRect ? Math.round(eRect.right) : 99999,
      };
    });

    const okBounds =
      dockCheck.dockLeft >= 0 &&
      dockCheck.dockRight <= dockCheck.vw &&
      dockCheck.exitRight <= dockCheck.vw &&
      dockCheck.dockScrollW <= dockCheck.dockClientW + 2;

    if (!okBounds) {
      console.error(`[FAIL] ${vp.name} Web Viewer Dock clipped/overflowed:`, dockCheck);
      failed = true;
    } else {
      console.log(`[PASS] ${vp.name} dockWidth=${dockCheck.dockWidth}px (viewport=${dockCheck.vw}px, exitRight=${dockCheck.exitRight}px)`);
    }

    await page.close();
  }

  // 3. Check Desktop .exe local web UI (internal/server/web/index.html)
  const desktopViewports = [
    { name: '1920x1080', width: 1920, height: 1080 },
    { name: '1366x768', width: 1366, height: 768 },
    { name: '960x720', width: 960, height: 720 },
  ];
  for (const vp of desktopViewports) {
    const page = await browser.newPage({ viewport: { width: vp.width, height: vp.height } });
    await page.goto(pathToFileURL(desktopWebPath).href, { waitUntil: 'domcontentloaded' });
    for (const tab of ['host', 'client', 'fleet']) {
      await page.evaluate((t) => {
        if (typeof switchTab === 'function') switchTab(t);
      }, tab);
      await page.waitForTimeout(80);
      const ov = await page.evaluate(() => ({
        scrollW: document.documentElement.scrollWidth,
        clientW: document.documentElement.clientWidth,
      }));
      if (ov.scrollW > ov.clientW + 2) {
        console.error(`[FAIL] DesktopUI ${vp.name} (${tab}) overflow: scrollWidth=${ov.scrollW} > clientWidth=${ov.clientW}`);
        failed = true;
      } else {
        console.log(`[PASS] DesktopUI ${vp.name} (${tab}) scrollW=${ov.scrollW} <= clientW=${ov.clientW}`);
      }
    }
    await page.close();
  }
} finally {
  await browser.close();
}

if (failed) {
  process.exit(1);
}
console.log('LAYOUT_REGRESSION_TESTS_OK');
