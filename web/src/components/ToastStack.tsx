import React from "react";
import type { ToastItem } from "../types";
import { IconAlert, IconCheckCircle, IconSparkles, IconX } from "./Icons";

interface ToastStackProps {
  toasts: ToastItem[];
  onDismiss: (id: number) => void;
}

export function ToastStack({ toasts, onDismiss }: ToastStackProps) {
  if (toasts.length === 0) return null;

  return (
    <div className="toast-stack" role="status" aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} className={`toast toast-${t.tone}`}>
          <span className="toast-icon" aria-hidden="true">
            {t.tone === "success" && <IconCheckCircle size={15} />}
            {t.tone === "error" && <IconAlert size={15} />}
            {t.tone === "info" && <IconSparkles size={15} />}
          </span>
          <span className="toast-msg">{t.message}</span>
          <button
            type="button"
            className="toast-close"
            onClick={() => onDismiss(t.id)}
            aria-label="Dismiss notification"
          >
            <IconX size={13} />
          </button>
        </div>
      ))}
    </div>
  );
}
