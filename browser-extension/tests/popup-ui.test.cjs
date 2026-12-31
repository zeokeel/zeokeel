// 弹窗真实浏览器走查（v3 主题 + 被控状态交互；本机没有 Playwright 时跳过）。
const test = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const { pathToFileURL } = require("node:url");

function loadChromium() {
  try {
    const pw = require(path.join(__dirname, "../../test/e2e/playwright/node_modules/@playwright/test"));
    return pw.chromium;
  } catch (_) {
    return null;
  }
}

const chromium = loadChromium();
const skip = chromium ? false : "未安装 Playwright（test/e2e/playwright）";
const POPUP = pathToFileURL(path.join(__dirname, "../src/popup.html")).href;

async function openPopup(browser, status, opts = {}) {
  const page = await browser.newPage({ viewport: { width: 390, height: 720 }, deviceScaleFactor: 2 });
  if (opts.scheme) await page.emulateMedia({ colorScheme: opts.scheme });
  const dialogs = [];
  page.on("dialog", async (d) => {
    dialogs.push(d.type());
    await d.dismiss();
  });
  await page.addInitScript(
    (initial) => {
      window.__popupMock = { status: initial, calls: [], delayStop: 0 };
      window.chrome = {
        runtime: {
          sendMessage: async (msg) => {
            window.__popupMock.calls.push(msg);
            if (msg.type === "stopAssistant") {
              if (window.__popupMock.delayStop) {
                await new Promise((r) => setTimeout(r, window.__popupMock.delayStop));
              }
              window.__popupMock.status = { ...window.__popupMock.status, working: 0 };
            }
            if (msg.type === "forget") {
              window.__popupMock.status = { state: "disconnected" };
            }
            return { ok: true, status: window.__popupMock.status };
          },
        },
      };
    },
    status,
  );
  await page.goto(POPUP);
  return { page, dialogs };
}

test("弹窗被控状态：连接卡切换为操作中条目，停止按钮与保护提示收敛（v3，ADR-554）", { skip, timeout: 60000 }, async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const { page } = await openPopup(browser, {
      state: "connected",
      paired: true,
      platformHost: "paas.corp.example",
      userName: "张三",
      working: 2,
      guardedTabs: 1,
    });
    await page.waitForSelector("#viewPaired:not([hidden])");
    assert.equal(await page.textContent("#statusChipText"), "已连接");
    assert.equal(await page.getAttribute("#device", "data-working"), "true");
    assert.equal(await page.textContent("#deviceLine"), "助理正在操作 2 个页面");
    assert.equal(await page.textContent("#platformLine"), "paas.corp.example · 张三");
    assert.equal(await page.textContent("#workingNote"), "可以随时停止，当前任务会立即中止。");
    assert.equal(await page.isVisible("#stopAssistant"), true);
    assert.match(await page.getAttribute("#stopAssistant", "class"), /\bdanger\b/);
    assert.doesNotMatch(await page.getAttribute("#stopAssistant", "class"), /danger-quiet/);
    assert.equal(await page.textContent("#guardNote"), "1 个页面处于保护中 · 刷新页面可解除");

    const styles = await page.evaluate(() => {
      const pick = (sel, props) => {
        const el = document.querySelector(sel);
        const cs = getComputedStyle(el);
        return Object.fromEntries(props.map((p) => [p, cs[p]]));
      };
      return {
        body: pick("body", ["width", "backgroundColor", "fontSize"]),
        device: pick("#device", ["borderRadius", "backgroundColor"]),
        stop: pick("#stopAssistant", ["borderRadius", "height"]),
        note: pick("#workingNote", ["backgroundColor"]),
        guard: pick("#guardNote", ["backgroundColor"]),
        chip: pick("#statusChip", ["borderRadius"]),
      };
    });
    assert.deepEqual(styles.body, { width: "360px", backgroundColor: "rgb(245, 246, 248)", fontSize: "14px" });
    assert.equal(styles.device.borderRadius, "12px");
    assert.equal(styles.stop.borderRadius, "8px");
    assert.equal(styles.stop.height, "32px");
    assert.equal(styles.note.backgroundColor, "rgba(0, 0, 0, 0)");
    assert.equal(styles.guard.backgroundColor, "rgba(0, 0, 0, 0)");
    assert.equal(styles.chip.borderRadius, "4px");
    await page.close();
  } finally {
    await browser.close();
  }
});

test("弹窗停止助理：点击后立即反馈正在停止，完成后回到已连接（v3 交互，ADR-554）", { skip, timeout: 60000 }, async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const { page } = await openPopup(browser, {
      state: "connected",
      paired: true,
      platformHost: "paas.corp.example",
      userName: "张三",
      working: 1,
      guardedTabs: 0,
    });
    await page.waitForSelector("#viewPaired:not([hidden])");
    await page.evaluate(() => {
      window.__popupMock.delayStop = 350;
    });
    await page.click("#stopAssistant");
    await page.waitForFunction(() => document.querySelector("#stopAssistant")?.textContent === "正在停止…");
    assert.equal(await page.isDisabled("#stopAssistant"), true);
    await page.waitForFunction(() => document.querySelector("#device")?.dataset.working === "false");
    assert.equal(await page.textContent("#deviceLine"), "已连接");
    assert.equal(await page.isVisible("#workingNote"), false);
    assert.match(await page.getAttribute("#stopAssistant", "class"), /danger-quiet/);
    assert.equal(
      await page.evaluate(() => window.__popupMock.calls.some((m) => m.type === "stopAssistant")),
      true,
    );
    await page.close();
  } finally {
    await browser.close();
  }
});

test("弹窗移除连接：弹窗内两步确认，不调用原生 confirm（v3 交互，ADR-554）", { skip, timeout: 60000 }, async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const { page, dialogs } = await openPopup(browser, {
      state: "connected",
      paired: true,
      platformHost: "paas.corp.example",
      userName: "张三",
      working: 0,
      guardedTabs: 0,
    });
    await page.waitForSelector("#viewPaired:not([hidden])");
    await page.click("#forget");
    assert.equal(await page.isVisible("#removeConfirm"), true);
    assert.equal(await page.isVisible("#pairedActions"), false);
    assert.equal(dialogs.length, 0);
    await page.click("#removeCancel");
    assert.equal(await page.isVisible("#removeConfirm"), false);
    assert.equal(await page.isVisible("#pairedActions"), true);
    await page.click("#forget");
    await page.click("#removeConfirmBtn");
    await page.waitForSelector("#viewPair:not([hidden])");
    assert.equal(dialogs.length, 0);
    assert.equal(
      await page.evaluate(() => window.__popupMock.calls.some((m) => m.type === "forget")),
      true,
    );
    await page.close();
  } finally {
    await browser.close();
  }
});

test("弹窗暗色：跟随系统使用 v3 暗色 token（ADR-554）", { skip, timeout: 60000 }, async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const { page } = await openPopup(
      browser,
      {
        state: "connected",
        paired: true,
        platformHost: "paas.corp.example",
        userName: "张三",
        working: 0,
        guardedTabs: 0,
      },
      { scheme: "dark" },
    );
    await page.waitForSelector("#viewPaired:not([hidden])");
    const styles = await page.evaluate(() => {
      const pick = (sel, props) => {
        const cs = getComputedStyle(document.querySelector(sel));
        return Object.fromEntries(props.map((p) => [p, cs[p]]));
      };
      return {
        body: pick("body", ["backgroundColor", "color"]),
        device: pick("#device", ["backgroundColor"]),
        chip: pick("#statusChip", ["color", "backgroundColor"]),
      };
    });
    assert.equal(styles.body.backgroundColor, "rgb(15, 17, 21)");
    assert.equal(styles.body.color, "rgb(230, 232, 238)");
    assert.equal(styles.device.backgroundColor, "rgb(23, 26, 33)");
    assert.equal(styles.chip.color, "rgb(76, 195, 138)");
    await page.close();
  } finally {
    await browser.close();
  }
});

test("弹窗未连接：表单控件沿用 v3 圆角与高度（ADR-554）", { skip, timeout: 60000 }, async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const { page } = await openPopup(browser, { state: "disconnected" });
    await page.waitForSelector("#viewPair:not([hidden])");
    assert.equal(await page.textContent("#statusChipText"), "未连接");
    await page.click("#manual summary");
    const styles = await page.evaluate(() => {
      const pick = (sel, props) => {
        const cs = getComputedStyle(document.querySelector(sel));
        return Object.fromEntries(props.map((p) => [p, cs[p]]));
      };
      return {
        input: pick("#platform", ["borderRadius", "height", "fontSize"]),
        button: pick("#manualPair", ["borderRadius", "height", "fontSize"]),
      };
    });
    assert.deepEqual(styles.input, { borderRadius: "8px", height: "36px", fontSize: "14px" });
    assert.deepEqual(styles.button, { borderRadius: "8px", height: "36px", fontSize: "14px" });
    await page.close();
  } finally {
    await browser.close();
  }
});
