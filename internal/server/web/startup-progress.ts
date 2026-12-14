interface Window {
  AideStartupProgress?: {
    begin(): void;
    advance(stage: number): void;
    finish(): void;
    fail(): void;
    setRetry(handler: (() => void) | null): void;
  };
}
(function () {
  'use strict';
  const node = document.getElementById('startup-progress');
  const label = document.getElementById('startup-progress-label');
  const meter = document.getElementById('startup-progress-meter') as HTMLProgressElement | null;
  const retry = document.getElementById('startup-progress-retry') as HTMLButtonElement | null;
  if (!node || !label || !meter || !retry) return;
  const steps = Array.from(node.querySelectorAll<HTMLElement>('[data-startup-step]'));
  let stage = -1;
  let watchdog = 0;
  let retryAction: (() => void) | null = null;
  function armWatchdog(): void {
    clearTimeout(watchdog);
    // A stalled WKWebView fetch must not leave an indefinite "connecting"
    // veil. Preserve the underlying error path and offer an explicit reload.
    watchdog = window.setTimeout(() => {
      if (!node!.hidden) window.AideStartupProgress?.fail();
    }, 45000);
  }
  function paint(next: number): void {
    stage = next;
    if (next < 4) meter!.value = next;
    const text = steps[next]?.textContent?.trim();
    if (text) label!.textContent = text;
  }
  window.addEventListener('aide:language', () => { if (stage >= 0 && !node.hidden) paint(stage); });
  retry.onclick = () => {
    if (retryAction) retryAction();
    else window.location.reload();
  };
  window.AideStartupProgress = {
    begin() { node.hidden = false; retry.hidden = true; meter.hidden = false; paint(0); armWatchdog(); },
    advance(next) { if (next > stage && next < 4 && !node.hidden && !meter.hidden) { paint(next); armWatchdog(); } },
    finish() { clearTimeout(watchdog); meter.value = 4; node.hidden = true; },
    setRetry(handler) { retryAction = handler; },
    fail() {
      clearTimeout(watchdog);
      stage = 4;
      meter.hidden = true;
      retry.hidden = false;
      label.textContent = steps[stage]?.textContent?.trim() || '';
      node.hidden = false;
    },
  };
})();
