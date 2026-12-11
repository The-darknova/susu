import React, { useEffect, useRef } from "react";
import type { ThemeMode } from "../types";

interface BinaryWaveBackdropProps {
  activeCount: number;
  motionPaused: boolean;
  theme: ThemeMode;
}

const FONT_FAMILY = 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", monospace';

export function BinaryWaveBackdrop({ activeCount, motionPaused, theme }: BinaryWaveBackdropProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const reducedMotion = window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches ?? false;
    const animate = !motionPaused && !reducedMotion;

    let width = 0;
    let height = 0;
    let dpr = 1;
    let rafId = 0;
    let lastDraw = 0;

    const resize = () => {
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      width = window.innerWidth;
      height = window.innerHeight;
      canvas.width = Math.max(1, Math.floor(width * dpr));
      canvas.height = Math.max(1, Math.floor(height * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    resize();

    const drawFrame = (timeMs: number) => {
      const t = timeMs * 0.001;
      const busy = activeCount > 0;
      const speedMul = busy ? 1.15 + Math.min(activeCount, 4) * 0.25 : 0.35;
      const phase = t * speedMul;

      ctx.clearRect(0, 0, width, height);

      const cellW = busy ? 26 : 30;
      const cellH = busy ? 22 : 26;
      const cols = Math.ceil(width / cellW) + 1;
      const rows = Math.ceil(height / cellH) + 1;

      const isLight = theme === "light";

      // Subtle glowing ribbon curves behind the binary matrix when active.
      if (busy) {
        const bands = isLight
          ? [
              { yFrac: 0.36, amp: 44, freq: 0.0055, speed: 1.35, color: "rgba(2, 132, 199, 0.14)" },
              { yFrac: 0.58, amp: 56, freq: 0.0042, speed: -1.05, color: "rgba(109, 40, 217, 0.11)" },
              { yFrac: 0.76, amp: 38, freq: 0.0068, speed: 0.9, color: "rgba(5, 150, 105, 0.10)" }
            ]
          : [
              { yFrac: 0.36, amp: 46, freq: 0.0055, speed: 1.35, color: "rgba(34, 211, 238, 0.14)" },
              { yFrac: 0.58, amp: 58, freq: 0.0042, speed: -1.05, color: "rgba(167, 139, 250, 0.12)" },
              { yFrac: 0.76, amp: 40, freq: 0.0068, speed: 0.9, color: "rgba(52, 211, 153, 0.10)" }
            ];

        for (const band of bands) {
          ctx.beginPath();
          const baseY = height * band.yFrac;
          for (let x = 0; x <= width; x += 24) {
            const y =
              baseY +
              Math.sin(x * band.freq + phase * band.speed) * band.amp +
              Math.cos(x * band.freq * 0.5 - phase * band.speed * 0.7) * (band.amp * 0.42);
            if (x === 0) ctx.moveTo(x, y);
            else ctx.lineTo(x, y);
          }
          ctx.strokeStyle = band.color;
          ctx.lineWidth = 2;
          ctx.stroke();
        }
      }

      ctx.font = `${busy ? 12 : 11}px ${FONT_FAMILY}`;
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";

      const bitTick = Math.floor(t * (busy ? 7 : 1.5));

      for (let r = 0; r < rows; r++) {
        const y = r * cellH + cellH * 0.5;
        const yNorm = y / Math.max(1, height);

        for (let c = 0; c < cols; c++) {
          const x = c * cellW + cellW * 0.5;

          // Layered traveling sinusoidal waves.
          const w1Center =
            0.38 +
            0.14 * Math.sin(c * 0.15 - phase * 1.4) +
            0.07 * Math.cos(c * 0.07 + phase * 0.9);
          const w2Center =
            0.66 +
            0.15 * Math.cos(c * 0.12 + phase * 1.1) +
            0.06 * Math.sin(c * 0.21 - phase * 1.6);

          const d1 = Math.abs(yNorm - w1Center);
          const d2 = Math.abs(yNorm - w2Center);

          const crest1 = Math.max(0, 1 - d1 / (busy ? 0.18 : 0.15));
          const crest2 = Math.max(0, 1 - d2 / (busy ? 0.20 : 0.14));
          const energy = Math.min(1, crest1 * crest1 * 1.1 + crest2 * crest2 * 0.95);

          // Skip distant background cells so the binary forms clean undulating waves.
          if (energy < (busy ? 0.05 : 0.12)) {
            continue;
          }

          const seed = (c * 73856093) ^ (r * 19349663) ^ (energy > 0.45 ? bitTick : bitTick >> 2);
          const bit = (seed & 1) === 0 ? "0" : "1";

          let alpha: number;
          if (busy) {
            alpha = Math.min(0.72, 0.08 + energy * 0.56);
          } else {
            alpha = Math.min(0.20, 0.03 + energy * 0.15);
          }

          // Pick wave palette color based on dominant wave crest.
          if (isLight) {
            if (crest1 >= crest2) {
              ctx.fillStyle = energy > 0.65 ? `rgba(2, 132, 199, ${alpha})` : `rgba(14, 116, 144, ${alpha})`;
            } else {
              ctx.fillStyle = energy > 0.65 ? `rgba(109, 40, 217, ${alpha})` : `rgba(5, 150, 105, ${alpha})`;
            }
          } else {
            if (crest1 >= crest2) {
              ctx.fillStyle = energy > 0.65 ? `rgba(103, 232, 249, ${alpha})` : `rgba(34, 211, 238, ${alpha})`;
            } else {
              ctx.fillStyle = energy > 0.65 ? `rgba(196, 181, 253, ${alpha})` : `rgba(52, 211, 153, ${alpha})`;
            }
          }

          ctx.fillText(bit, x, y);
        }
      }
    };

    const tick = (now: number) => {
      if (document.hidden) {
        rafId = window.requestAnimationFrame(tick);
        return;
      }
      // ~30fps cap keeps CPU light while remaining fluid.
      if (now - lastDraw >= 32) {
        lastDraw = now;
        drawFrame(now);
      }
      rafId = window.requestAnimationFrame(tick);
    };

    drawFrame(performance.now());
    if (animate) {
      rafId = window.requestAnimationFrame(tick);
    }

    const onResize = () => {
      resize();
      drawFrame(performance.now());
    };
    window.addEventListener("resize", onResize);

    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      window.removeEventListener("resize", onResize);
    };
  }, [activeCount, motionPaused, theme]);

  return <canvas ref={canvasRef} className="binary-wave-canvas" aria-hidden="true" />;
}
