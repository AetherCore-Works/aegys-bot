#!/usr/bin/env node
/**
 * Lightweight Playwright collector bridge for Aegys Sentinel.
 *
 * Usage:
 *   node scripts/sentinel-playwright.mjs --url <https://...> [--wait-selector <css>] [--extract-selector <css>] [--timeout-ms 30000]
 *
 * Requires optional local Playwright installation:
 *   npm install playwright && npx playwright install chromium
 */

function parseArgs(argv) {
  const args = { timeoutMs: 30000 };
  for (let i = 0; i < argv.length; i++) {
    const k = argv[i];
    const v = argv[i + 1];
    if (k === "--url" && v) {
      args.url = v;
      i++;
    } else if (k === "--wait-selector" && v) {
      args.waitSelector = v;
      i++;
    } else if (k === "--extract-selector" && v) {
      args.extractSelector = v;
      i++;
    } else if (k === "--timeout-ms" && v) {
      const parsed = Number.parseInt(v, 10);
      if (Number.isFinite(parsed) && parsed > 0) args.timeoutMs = parsed;
      i++;
    }
  }
  return args;
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (!opts.url) {
    console.error("Missing required --url argument");
    process.exit(2);
  }

  let playwright;
  try {
    playwright = await import("playwright");
  } catch {
    console.error(
      "Playwright is not installed. Run: npm install playwright && npx playwright install chromium"
    );
    process.exit(1);
  }

  const browser = await playwright.chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({
      userAgent:
        "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    });
    const page = await context.newPage();
    page.setDefaultTimeout(opts.timeoutMs);

    await page.goto(opts.url, { waitUntil: "domcontentloaded", timeout: opts.timeoutMs });
    if (opts.waitSelector) {
      await page.waitForSelector(opts.waitSelector, { timeout: opts.timeoutMs });
    }

    let output;
    if (opts.extractSelector) {
      output = await page.locator(opts.extractSelector).first().innerHTML();
    } else {
      output = await page.content();
    }
    process.stdout.write(output ?? "");
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error(err?.message || String(err));
  process.exit(1);
});
