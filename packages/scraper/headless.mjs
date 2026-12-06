#!/usr/bin/env node
/**
 * Optional Playwright headless fallback for packages/scraper (AGYGATEWAY-13).
 *
 * Usage:
 *   node packages/scraper/headless.mjs <url>
 *
 * Security:
 * - Blocks non-HTTP(S) schemes and private/localhost/link-local/metadata hosts inside Chromium too.
 * - Enforces a strict navigation timeout and aborts heavy binary assets (images/media/fonts).
 */

const targetUrl = process.argv[2] || process.env.SCRAPER_URL || "";
const timeoutMs = Number.parseInt(process.env.SCRAPER_TIMEOUT_MS || "12000", 10) || 12000;

if (!targetUrl) {
  console.error("Usage: node packages/scraper/headless.mjs <url>");
  process.exit(1);
}

function isBlockedHost(hostname) {
  const h = String(hostname || "").toLowerCase().replace(/\.$/, "");
  if (!h) return true;
  if (
    h === "localhost" ||
    h === "ip6-localhost" ||
    h === "metadata.google.internal" ||
    h === "host.docker.internal" ||
    h.endsWith(".localhost") ||
    h.endsWith(".local") ||
    h.endsWith(".internal")
  ) {
    return true;
  }
  if (/^(127\.|10\.|192\.168\.|169\.254\.|0\.|100\.(6[4-9]|[7-9]\d|1[0-1]\d|12[0-7])\.|172\.(1[6-9]|2\d|3[0-1])\.)/.test(h)) {
    return true;
  }
  if (h === "::1" || h === "[::1]" || h.startsWith("fe80:") || h.startsWith("fc") || h.startsWith("fd")) {
    return true;
  }
  return false;
}

async function main() {
  let chromium;
  try {
    ({ chromium } = await import("playwright"));
  } catch (err) {
    console.error("Playwright is not installed. Run `npm install playwright && npx playwright install chromium`.");
    process.exit(2);
  }

  const parsed = new URL(targetUrl);
  if ((parsed.protocol !== "http:" && parsed.protocol !== "https:") || isBlockedHost(parsed.hostname)) {
    console.error(`Blocked by SSRF policy: ${targetUrl}`);
    process.exit(3);
  }

  const browser = await chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({
      userAgent: "AegysScraper/1.0 (+https://github.com/AetherCore-Works/aegys-bot)",
    });
    const page = await context.newPage();

    await page.route("**/*", (route) => {
      const req = route.request();
      const type = req.resourceType();
      if (type === "image" || type === "media" || type === "font") {
        return route.abort();
      }
      try {
        const u = new URL(req.url());
        if ((u.protocol !== "http:" && u.protocol !== "https:") || isBlockedHost(u.hostname)) {
          return route.abort();
        }
      } catch {
        return route.abort();
      }
      return route.continue();
    });

    await page.goto(targetUrl, { waitUntil: "networkidle", timeout: timeoutMs });
    const html = await page.content();
    process.stdout.write(html);
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error(err?.message || String(err));
  process.exit(1);
});
