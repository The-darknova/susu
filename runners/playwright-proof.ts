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
  if (!out["url"] || !out["out-dir"] || !out["commit"]) {
    console.error("Usage: bun run playwright-proof.ts --url <url> --out-dir <dir> --commit <sha> [--task-id id]");
    process.exit(2);
  }
  return {
    taskId: out["task-id"] || "task",
    url: out["url"],
    outDir: resolve(out["out-dir"]),
    commit: out["commit"],
    projectType: out["project-type"] || "web",
    criteriaFile: out["criteria-file"],
    testScript: out["test-script"],
  };
}

function sha256File(path: string): string {
  const data = readFileSync(path);
  return createHash("sha256").update(data).digest("hex");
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

  // Fallback to ~/.cache/ms-playwright if present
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

    // Exercise interactive clickable controls gently for video & layout proof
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

    // Mobile viewport check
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

    // Restore desktop viewport for clean final frame in video
    await page.setViewportSize({ width: 1280, height: 720 });
    await page.waitForTimeout(500);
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
