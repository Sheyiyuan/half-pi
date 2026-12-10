import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import type { VirtuosoHandle, VirtuosoProps } from "react-virtuoso";
import { afterEach, vi } from "vitest";

vi.mock("react-virtuoso", async importOriginal => {
  const virtuoso = await importOriginal<typeof import("react-virtuoso")>();
  const { createElement, forwardRef } = await import("react");
  // Keep the real virtual list, with fixed measurements in place of jsdom's zero-size layout.
  const measurements = { viewportHeight: 600, itemHeight: 60 };
  return {
    ...virtuoso,
    Virtuoso: forwardRef<VirtuosoHandle, VirtuosoProps<unknown, unknown>>(
      (props, ref) => createElement(virtuoso.VirtuosoMockContext.Provider, { value: measurements },
        createElement(virtuoso.Virtuoso, { ...props, ref }),
      ),
    ),
  };
});

// Node's Web Storage globals can shadow the jsdom browser stores in Vitest.
const { jsdom } = globalThis as typeof globalThis & { jsdom: { window: Window } };
for (const key of ["localStorage", "sessionStorage"] as const) {
  Object.defineProperty(window, key, { value: jsdom.window[key], configurable: true });
}

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
  delete document.documentElement.dataset.theme;
});

Element.prototype.hasPointerCapture ??= () => false;
Element.prototype.setPointerCapture ??= () => {};
Element.prototype.releasePointerCapture ??= () => {};
Element.prototype.scrollIntoView ??= () => {};
Element.prototype.scrollTo ??= function (optionsOrX: ScrollToOptions | number = {}, y?: number) {
  const options = typeof optionsOrX === "number" ? { left: optionsOrX, top: y } : optionsOrX;
  const { scrollLeft, scrollTop } = this;
  this.scrollLeft = options.left ?? this.scrollLeft;
  this.scrollTop = options.top ?? this.scrollTop;
  if (scrollLeft !== this.scrollLeft || scrollTop !== this.scrollTop) {
    queueMicrotask(() => this.dispatchEvent(new Event("scroll")));
  }
};
Element.prototype.scrollBy ??= function (optionsOrX: ScrollToOptions | number = {}, y?: number) {
  const options = typeof optionsOrX === "number" ? { left: optionsOrX, top: y } : optionsOrX;
  this.scrollTo({ left: this.scrollLeft + (options.left ?? 0), top: this.scrollTop + (options.top ?? 0) });
};

// jsdom Blob lacks the modern browser arrayBuffer method.
Blob.prototype.arrayBuffer ??= function () {
  return new Promise<ArrayBuffer>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as ArrayBuffer);
    reader.onerror = () => reject(reader.error);
    reader.readAsArrayBuffer(this);
  });
};

globalThis.ResizeObserver ??= class ResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
};
