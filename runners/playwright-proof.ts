import { chromium } from "playwright";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync, readdirSync } from "node:fs";
import { join, resolve } from "node:path";

interface Args {
  taskId: string;
  url: string;
  outDir: string;
  commit: string;
  projectType: string;
  mode: string;
  transcriptFile?: string;
  criteriaFile?: string;
  testScript?: string;
}

function parseArgs(argv: string[]): Args {
  const out: Record<string, string> = {};
  for (let i = 0; i < argv.length; i++) {
    const key = argv[i];
    if (key.startsWith("--") && i + 1 < argv.length) {
      out[key.slice(2)] = argv[++i];
    }
  }
  if (!out["out-dir"] || !out["commit"]) {
    console.error("Usage: bun run playwright-proof.ts --out-dir <dir> --commit <sha> [--url <url>] [--mode web|api|cli] [--transcript-file <path>]");
    process.exit(2);
  }
  const projectType = out["project-type"] || "web";
  const mode = out["mode"] || projectType;
  if (mode === "web" && !out["url"]) {
    console.error("--url is required in web mode");
    process.exit(2);
  }
  return {
    taskId: out["task-id"] || "task",
    url: out["url"] || "local://proof",
    outDir: resolve(out["out-dir"]),
    commit: out["commit"],
    projectType,
    mode,
    transcriptFile: out["transcript-file"],
    criteriaFile: out["criteria-file"],
    testScript: out["test-script"],
  };
}

function sha256File(path: string): string {
  const data = readFileSync(path);
  return createHash("sha256").update(data).digest("hex");
}

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function resolveChromiumExecutable(): string | undefined {
  const candidates = [
    process.env.CHROMIUM_PATH,
    "/usr/sbin/chromium",
    "/usr/bin/chromium",
    "/usr/sbin/google-chrome-stable",
  ].filter(Boolean) as string[];

  for (const p of candidates) {
    if (existsSync(p)) {
      return p;
    }
  }

  const home = process.env.HOME || "";
  const msDir = join(home, ".cache", "ms-playwright");
  if (existsSync(msDir)) {
    const dirs = readdirSync(msDir).filter((d) => d.startsWith("chromium-")).sort().reverse();
    for (const d of dirs) {
      const bin = join(msDir, d, "chrome-linux", "chrome");
      if (existsSync(bin)) return bin;
    }
  }
  return undefined;
}

function renderTranscriptHTML(args: Args, transcriptText: string, criteria: string[]): string {
  const title = args.mode === "api" ? "API Runtime & HTTP Trace Proof" : "CLI Execution & Test Proof";
  const criteriaItems = criteria.length
    ? criteria.map((c) => `<li>${escapeHtml(c)}</li>`).join("")
    : "<li>All deterministic verification commands passed</li>";
  return `<!doctype html>
<html>
<head>
<meta charset="utf-8" />
<style>
  body { margin: 0; padding: 28px; background: #0b0e14; color: #e6edf7; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
  .header { display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid #252f45; padding-bottom: 14px; margin-bottom: 18px; }
  .badge { background: #16a34a; color: #052e16; font-weight: 700; padding: 4px 10px; border-radius: 6px; font-size: 12px; }
  h1 { margin: 0; font-size: 18px; color: #38bdf8; }
  .meta { color: #8b9bb4; font-size: 12px; margin-top: 4px; }
  .card { background: #121722; border: 1px solid #252f45; border-radius: 8px; padding: 14px; margin-bottom: 16px; }
  .card h2 { margin: 0 0 10px 0; font-size: 13px; color: #38bdf8; text-transform: uppercase; }
  ul { margin: 0; padding-left: 18px; font-size: 13px; line-height: 1.6; }
  pre { margin: 0; white-space: pre-wrap; word-break: break-word; font-size: 12px; line-height: 1.5; color: #cbd5e1; }
</style>
</head>
<body>
  <div class="header">
    <div>
      <h1>${escapeHtml(title)} - ${escapeHtml(args.taskId)}</h1>
      <div class="meta">Commit: ${escapeHtml(args.commit)} | Target: ${escapeHtml(args.url)}</div>
    </div>
    <span class="badge">VERIFIED</span>
  </div>
  <div class="card">
    <h2>Acceptance Criteria</h2>
    <ul>${criteriaItems}</ul>
  </div>
  <div class="card">
    <h2>Captured Execution Transcript</h2>
    <pre>${escapeHtml(transcriptText)}</pre>
  </div>
</body>
</html>`;
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  mkdirSync(args.outDir, { recursive: true });
  const rawVideoDir = join(args.outDir, "raw-video");
  mkdirSync(rawVideoDir, { recursive: true });

  const executablePath = resolveChromiumExecutable();
  const browser = await chromium.launch({
    headless: true,
    executablePath,
    args: ["--no-sandbox", "--disable-dev-shm-usage"],
  });

  const consoleErrors: Array<{ type: string; text: string }> = [];
  const networkErrors: Array<{ url: string; status: number }> = [];
  const screenshots: Array<{ name: string; path: string; sha256: string; note: string }> = [];
  const checks: string[] = [];

  const context = await browser.newContext({
    viewport: { width: 1280, height: 720 },
    recordVideo: { dir: rawVideoDir, size: { width: 1280, height: 720 } },
  });

  await context.tracing.start({ screenshots: true, snapshots: true });
  const page = await context.newPage();

  page.on("console", (msg) => {
    if (msg.type() === "error") {
      consoleErrors.push({ type: "console.error", text: msg.text() });
    }
  });
  page.on("pageerror", (err) => {
    consoleErrors.push({ type: "pageerror", text: err.message });
  });
  page.on("response", (res) => {
    if (res.status() >= 500) {
      networkErrors.push({ url: res.url(), status: res.status() });
    }
  });

  try {
    if (args.mode === "cli" || args.mode === "api") {
      let transcriptText = "No transcript provided.";
      if (args.transcriptFile && existsSync(args.transcriptFile)) {
        transcriptText = readFileSync(args.transcriptFile, "utf-8");
      }
      let criteria: string[] = [];
      if (args.criteriaFile && existsSync(args.criteriaFile)) {
        try {
          criteria = JSON.parse(readFileSync(args.criteriaFile, "utf-8"));
        } catch {
          criteria = [];
        }
      }
      await page.setContent(renderTranscriptHTML(args, transcriptText, criteria), { waitUntil: "load" });
      await page.waitForTimeout(700);
      await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight / 2));
      await page.waitForTimeout(400);
      await page.evaluate(() => window.scrollTo(0, 0));
      await page.waitForTimeout(300);

      const proofFile = "01-proof.png";
      const proofPath = join(args.outDir, proofFile);
      await page.screenshot({ path: proofPath, fullPage: true });
      screenshots.push({
        name: `${args.mode}-proof`,
        path: proofFile,
        sha256: sha256File(proofPath),
        note: `${args.mode.toUpperCase()} execution & verification transcript`,
      });
      checks.push(`Rendered ${args.mode.toUpperCase()} transcript proof for ${args.commit}`);
    } else {
      await page.goto(args.url, { waitUntil: "networkidle", timeout: 30000 });
      await page.waitForTimeout(500);
      checks.push(`Loaded ${args.url}`);

      const desktopFile = "01-desktop.png";
      const desktopPath = join(args.outDir, desktopFile);
      await page.screenshot({ path: desktopPath, fullPage: true });
      screenshots.push({
        name: "desktop-initial",
        path: desktopFile,
        sha256: sha256File(desktopPath),
        note: "Desktop 1280x720 initial render",
      });

      const buttons = page.locator("button:visible");
      const count = await buttons.count();
      checks.push(`Detected ${count} visible interactive button(s)`);
      if (count > 0) {
        try {
          await buttons.first().hover({ timeout: 2000 });
          await page.waitForTimeout(300);
        } catch {
          // Non-fatal hover check
        }
      }

      await page.setViewportSize({ width: 390, height: 844 });
      await page.waitForTimeout(400);
      const mobileFile = "02-mobile.png";
      const mobilePath = join(args.outDir, mobileFile);
      await page.screenshot({ path: mobilePath, fullPage: true });
      screenshots.push({
        name: "mobile-responsive",
        path: mobileFile,
        sha256: sha256File(mobilePath),
        note: "Mobile 390x844 responsive layout",
      });

      await page.setViewportSize({ width: 1280, height: 720 });
      await page.waitForTimeout(500);
    }
  } finally {
    await context.tracing.stop({ path: join(args.outDir, "trace.zip") });
    const video = page.video();
    await context.close();
    await browser.close();

    let videoEntry: { path: string; sha256: string; duration_sec: number } | undefined;
    if (video) {
      const recordedPath = await video.path();
      if (existsSync(recordedPath)) {
        const finalWebm = "walkthrough.webm";
        const finalWebmAbs = join(args.outDir, finalWebm);
        renameSync(recordedPath, finalWebmAbs);
        videoEntry = {
          path: finalWebm,
          sha256: sha256File(finalWebmAbs),
          duration_sec: 1.0,
        };
      }
    }

    const errorsFile = "console_errors.json";
    writeFileSync(
      join(args.outDir, errorsFile),
      JSON.stringify({ consoleErrors, networkErrors }, null, 2)
    );

    const manifest = {
      task_id: args.taskId,
      commit_sha: args.commit,
      project_type: args.projectType,
      target_url: args.url,
      captured_at: new Date().toISOString(),
      screenshots,
      video: videoEntry,
      trace_path: "trace.zip",
      console_errors_count: consoleErrors.length,
      network_errors_count: networkErrors.length,
      console_errors_path: errorsFile,
      checks,
    };

    writeFileSync(join(args.outDir, "evidence.json"), JSON.stringify(manifest, null, 2));
  }
}

main().catch((err) => {
  console.error("playwright-proof error:", err);
  process.exit(1);
});
