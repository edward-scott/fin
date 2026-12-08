[← Chapter 5: Web Server, Datastar & Brotli](05-Web-Server-and-Datastar.md) | [Contents](../README.md) | [Next: Application Entry Point & Test Suite →](07-Application-Entry-and-Tests.md)

# Chapter 6: Frontend UI & Asset Packaging

This chapter implements Fin's browser layer using **UI5 Web Components** (SAP Horizon theme), **Google Chart Web Components** (`<google-chart>`), **Datastar v1**, and compiled **`quicktemplate`** views—packaged with **`esbuild`** and embedded directly into the Go binary via `//go:embed`.

---

## 6.1 Why UI5 Web Components?

Choosing a UI toolkit for a server-driven hypermedia application (Go + Datastar) is very different from choosing one for a React or Vue SPA. Most popular component libraries (MUI, Ant Design, Chakra, Radix) require a heavyweight JavaScript framework runtime and virtual DOM just to render a button or table. **SAP's open-source UI5 Web Components** (`@ui5/webcomponents`, `@ui5/webcomponents-fiori`, `@ui5/webcomponents-icons`) solve that problem cleanly—and pair remarkably well with both **Datastar** and **LLM-assisted literate programming**:

1. **Framework-Agnostic Standard Custom Elements**: UI5 components are built on W3C Custom Elements and Shadow DOM. They mount, update, and emit standard DOM events directly inside server-rendered HTML (`.qtpl`) without React, Vue, Angular, or client-side hydration pipelines. Datastar morphs `<ui5-button>`, `<ui5-checkbox>`, `<ui5-card>`, and `<ui5-table>` identically to native `<div>` or `<input>` tags.
2. **Enterprise Financial Polish Out of the Box (SAP Horizon)**: Personal finance applications are dense, data-heavy tools—shell bars, KPI cards, hierarchical trees, sortable tables, semantic status badges, and feedback banners. UI5's **SAP Horizon** design system provides consistent spacing, typography, focus rings, contrast, and semantic palettes (`design="Emphasized"`, `design="Attention"`, `color-scheme="8"`) without hand-crafting thousands of lines of fragile custom CSS.
3. **Built-In Accessibility (ARIA & Keyboard Navigation)**: Screen-reader landmarks, ARIA roles, keyboard focus traversal, and roving table navigation (`Up`/`Down`/`PageUp`/`PageDown`/`Home`/`End`—even integrated with virtual scrolling!) ship inside the components rather than being bolted on as an afterthought.
4. **Shadow DOM Encapsulation & Lean Tree-Shaking**: Each component isolates its internal styling inside Shadow DOM, preventing CSS regressions across views. Because each UI5 component lives in its own ES module (`@ui5/webcomponents/dist/Button.js`, `Table.js`, `TableVirtualizer.js`, etc.), we import **only** the ~19 components and 14 icons Fin uses, and `esbuild` tree-shakes everything else—yielding a minified, Brotli-compressed `app.js` of ~96 KB *including* Datastar.
5. **High-Scale Data Primitives (`<ui5-table-virtualizer>`)**: Combining `<ui5-table overflow-mode="Scroll">` with `<ui5-table-virtualizer>` brings sticky column headers, direct scrollbar scrubbing across thousands of rows, and **O(1)** constant DOM footprint directly to a server-rendered Go app—without writing a custom virtual scroll engine in JavaScript.
6. **High Legibility for Humans and LLMs**: In a literate codebase, declarative semantic markup such as:
   ```html
   <ui5-table-header-cell interactive sort-indicator="Descending" data-on:header-click="...">
   ```
   communicates intent immediately to both a human reader and an LLM—unlike deeply nested utility-class `<div>` soups where layout, state, and semantics blur together.
7. **One Nuance to Know (and Why It's Documented Right Here)**: Because UI5 components reflect default property values and internal host markers onto DOM attributes (for example, `accessible-role="Button"` or `desktop`), Datastar's DOM morpher would otherwise strip those attributes whenever the server HTML omits them. Documenting this interaction explicitly in our literate chapter—and neutralizing it in 40 lines via `web/src/ui5-bridge.js` below—keeps the entire UI5 + Datastar stack rock-solid.

---

## 6.2 Datastar's Frontend Packaging Approach

Rather than shipping unbundled ES-module import maps that trigger dozens of fragile CDN requests for UI5's internal modules and theme JSON files, we adopt Datastar's recommended packaging workflow:

1. Declare our web component packages (`@ui5/webcomponents`, `@ui5/webcomponents-fiori`, `@ui5/webcomponents-icons`, `@google-web-components/google-chart`) and `esbuild` in `web/package.json`.
2. Fetch and pin the official **Datastar v1.0.5** runtime (`bundles/datastar.js`) into `web/vendor/datastar.js` inside our build script `web/build.mjs`, then bundle everything with `esbuild` (ESM output with code-splitting enabled so UI5's dynamic theme/i18n chunks resolve cleanly) into `internal/static/dist/`.
3. Embed `internal/static/dist/` into the Go binary with `//go:embed all:dist` and serve it through our Brotli HTTP middleware.

```json web/package.json
{
  "name": "fin-web-assets",
  "version": "1.0.0",
  "private": true,
  "type": "module",
  "scripts": {
    "build": "node build.mjs"
  },
  "dependencies": {
    "@google-web-components/google-chart": "^5.1.0",
    "@ui5/webcomponents": "^2.29.0",
    "@ui5/webcomponents-fiori": "^2.29.0",
    "@ui5/webcomponents-icons": "^2.29.0"
  },
  "devDependencies": {
    "esbuild": "^0.28.2"
  }
}
```

### The `esbuild` Packaging Script

`web/build.mjs` ensures `web/vendor/datastar.js` (Datastar v1.0.5) is present, cleans `../internal/static/dist`, and invokes `esbuild` to bundle both JavaScript and CSS.

```js web/build.mjs
import * as esbuild from "esbuild";
import fs from "node:fs";
import path from "node:path";

const DATASTAR_VERSION = "v1.0.5";
const DATASTAR_URL = `https://cdn.jsdelivr.net/gh/starfederation/datastar@${DATASTAR_VERSION}/bundles/datastar.js`;
const vendorDir = path.resolve("vendor");
const datastarFile = path.join(vendorDir, "datastar.js");
const outDir = path.resolve("../internal/static/dist");

async function ensureDatastar() {
  if (fs.existsSync(datastarFile) && fs.statSync(datastarFile).size > 1000) {
    return;
  }
  fs.mkdirSync(vendorDir, { recursive: true });
  console.log(`Downloading Datastar ${DATASTAR_VERSION} from ${DATASTAR_URL}...`);
  const res = await fetch(DATASTAR_URL);
  if (!res.ok) {
    throw new Error(`Failed to fetch Datastar bundle: HTTP ${res.status}`);
  }
  const text = await res.text();
  fs.writeFileSync(datastarFile, text, "utf8");
}

await ensureDatastar();

fs.rmSync(outDir, { recursive: true, force: true });
fs.mkdirSync(outDir, { recursive: true });

await esbuild.build({
  entryPoints: {
    app: "src/main.js",
    styles: "src/styles.css",
  },
  outdir: outDir,
  bundle: true,
  splitting: true,
  format: "esm",
  minify: true,
  sourcemap: false,
  target: ["es2022"],
  logLevel: "info",
});

console.log(`Bundled Fin frontend assets into ${outDir}`);
```

---

## 6.3 Client Entrypoint, Datastar–UI5 Bridge & Dynamic Viewport Sizing

We import **only** the UI5 Web Components and icons actually used by Fin so `esbuild` keeps the bundle lean.

### Preserving UI5 State During Datastar Morphs (`web/src/ui5-bridge.js`)

Because Datastar's DOM morph removes any attribute on a live element that is absent from the incoming server HTML, we install a small compatibility bridge on `UI5Element.prototype.removeAttribute` in `web/src/ui5-bridge.js`:

- **Why patch `removeAttribute` instead of `attributeChangedCallback`?** Browser `customElements.define()` snapshots `attributeChangedCallback` at component registration time, and `esbuild --splitting` hoists UI5 component definitions into shared chunks that evaluate before `main.js`'s body runs. Intercepting `UI5Element.prototype.removeAttribute` is resolved dynamically via the prototype chain, so it works reliably regardless of chunk ordering.
- **What it preserves**: UI5's self-reflected default attributes (such as `accessible-role="Button"`, `value-state="None"`, `wrapping-type="Normal"`, `value="on"`) and internal host markers (`desktop`, `ui5-*`, `data-sap-ui-fastnavgroup`, `ui5-table-row-base`, `ui5-table-cell-base`). Without this bridge, removing a non-Boolean reflected attribute sets the corresponding UI5 enum property to `null`, crashing `Button._render()` and deadlocking UI5's shared render queue for every component on the page (including `<ui5-checkbox>`).
- **What still clears normally**: Boolean attributes such as `checked` bypass restoration so server-driven checkbox updates clear seamlessly.

### Dynamic Viewport Height Sizing (`syncVirtualTableHeight`)

Virtualized tables require a definite CSS height so the inner scroll container knows its viewport size. Rather than hardcoding a fixed pixel height (which leaves wasted whitespace on tall monitors or clips on laptops), `web/src/main.js` measures `#tbl-transactions`'s exact distance from the top of the document and writes the remaining viewport height into the CSS custom property `--fin-tx-table-height` on `document.documentElement` (`<html>`). Because Datastar only morphs `#app` or `#tbl-transactions`—never `<html>`—the computed height persists without flickering across morphs, automatically adapts when the filter bar wraps or the Split Editor opens, and invokes `virt._onScroll()` whenever the window grows taller so `TableVirtualizer` immediately fetches any newly exposed rows.

```js web/src/ui5-bridge.js
// Compatibility bridge between Datastar's DOM morph and UI5 Web Components.
//
// UI5 reflects default property values and internal host markers onto host attributes.
// During a Datastar fat-morph, attributes omitted from server HTML are removed via
// removeAttribute(), which otherwise sets UI5 string/enum properties to null (crashing
// UI5's shared RenderQueue and freezing checkbox/component re-renders) and strips
// host styling markers. Intercepting removeAttribute() on UI5Element.prototype works
// regardless of esbuild chunk ordering, restores non-Boolean default property values,
// and lets Boolean properties (e.g. checked) clear normally.
import UI5Element from "@ui5/webcomponents-base/dist/UI5Element.js";
import { kebabToCamelCase } from "@ui5/webcomponents-base/dist/util/StringHelper.js";

const ui5DefaultStates = new WeakMap();
function getUI5DefaultState(ctor) {
  let defaults = ui5DefaultStates.get(ctor);
  if (!defaults) {
    try {
      defaults = { ...new ctor()._state };
    } catch {
      defaults = {};
    }
    ui5DefaultStates.set(ctor, defaults);
  }
  return defaults;
}

const UI5_INTERNAL_ATTRS = new Set([
  "desktop",
  "data-sap-ui-fastnavgroup",
  "has-icon",
  "icon-only",
  "breakpoint-size",
  "_aria-level",
  "ui5-table-row-base",
  "ui5-table-cell-base",
]);

const origUI5RemoveAttribute = UI5Element.prototype.removeAttribute;
UI5Element.prototype.removeAttribute = function (name) {
  if (!this._doNotSyncAttributes?.has(name)) {
    const meta = this.constructor.getMetadata?.();
    const pureTag = meta?.getPureTag?.();
    if (name === pureTag || UI5_INTERNAL_ATTRS.has(name)) {
      return;
    }
    const props = meta?.getProperties?.();
    if (props) {
      const propName = kebabToCamelCase(name.replace(/^ui5-/, ""));
      if (Object.prototype.hasOwnProperty.call(props, propName) && props[propName].type !== Boolean) {
        const defVal = getUI5DefaultState(this.constructor)[propName];
        if (defVal !== undefined && defVal !== null) {
          if (this[propName] !== defVal) {
            this[propName] = defVal;
          }
          if (this._rendered) {
            this._updateAttribute(propName, this[propName]);
          }
          return;
        }
      }
    }
  }
  return origUI5RemoveAttribute.call(this, name);
};
```

```js web/src/main.js
// Datastar v1 reactive hypermedia runtime
import "../vendor/datastar.js";

// Patch UI5Element lifecycle before any UI5 component calls customElements.define()
import "./ui5-bridge.js";

// UI5 Web Components core theming & assets (SAP Horizon)
import { setTheme } from "@ui5/webcomponents-base/dist/config/Theme.js";
import "@ui5/webcomponents/dist/Assets.js";
import "@ui5/webcomponents-fiori/dist/Assets.js";

// UI5 Fiori & Core Web Components used in Fin
import "@ui5/webcomponents-fiori/dist/ShellBar.js";
import "@ui5/webcomponents/dist/Button.js";
import "@ui5/webcomponents/dist/Card.js";
import "@ui5/webcomponents/dist/CardHeader.js";
import "@ui5/webcomponents/dist/CheckBox.js";
import "@ui5/webcomponents/dist/Icon.js";
import "@ui5/webcomponents/dist/Input.js";
import "@ui5/webcomponents/dist/Label.js";
import "@ui5/webcomponents/dist/MessageStrip.js";
import "@ui5/webcomponents/dist/Option.js";
import "@ui5/webcomponents/dist/Panel.js";
import "@ui5/webcomponents/dist/Select.js";
import "@ui5/webcomponents/dist/Table.js";
import "@ui5/webcomponents/dist/TableVirtualizer.js";
import "@ui5/webcomponents/dist/TableHeaderRow.js";
import "@ui5/webcomponents/dist/TableHeaderCell.js";
import "@ui5/webcomponents/dist/TableRow.js";
import "@ui5/webcomponents/dist/TableCell.js";
import "@ui5/webcomponents/dist/Tag.js";
import "@ui5/webcomponents/dist/Title.js";

// UI5 Icons
import "@ui5/webcomponents-icons/dist/bar-chart.js";
import "@ui5/webcomponents-icons/dist/list.js";
import "@ui5/webcomponents-icons/dist/tree.js";
import "@ui5/webcomponents-icons/dist/action-settings.js";
import "@ui5/webcomponents-icons/dist/upload.js";
import "@ui5/webcomponents-icons/dist/split.js";
import "@ui5/webcomponents-icons/dist/add.js";
import "@ui5/webcomponents-icons/dist/delete.js";
import "@ui5/webcomponents-icons/dist/edit.js";
import "@ui5/webcomponents-icons/dist/filter.js";
import "@ui5/webcomponents-icons/dist/refresh.js";
import "@ui5/webcomponents-icons/dist/accept.js";
import "@ui5/webcomponents-icons/dist/decline.js";
import "@ui5/webcomponents-icons/dist/money-bills.js";

// Google Chart Web Component
import "@google-web-components/google-chart";

setTheme("sap_horizon");

// Dynamically size the virtualized Transactions table to fill the remaining viewport height
// without causing page-level vertical overflow, and notify TableVirtualizer when height grows.
function syncVirtualTableHeight() {
  const txTable = document.getElementById("tbl-transactions");
  if (!txTable) return;
  const rect = txTable.getBoundingClientRect();
  const topInDoc = rect.top + window.scrollY;
  // Reserve 16px card body bottom padding + 20px page bottom padding + border/shadow slack.
  const available = Math.max(420, Math.floor(window.innerHeight - topInDoc - 44));
  const prev = parseInt(document.documentElement.style.getPropertyValue("--fin-tx-table-height"), 10);
  if (!prev || Math.abs(available - prev) > 2) {
    document.documentElement.style.setProperty("--fin-tx-table-height", `${available}px`);
    const virt = document.getElementById("tx-virtualizer");
    if (virt && typeof virt._onScroll === "function") {
      requestAnimationFrame(() => virt._onScroll());
    }
  }
}

document.addEventListener("DOMContentLoaded", () => {
  requestAnimationFrame(syncVirtualTableHeight);
});
document.addEventListener("datastar-fetch", (e) => {
  if (e.detail?.type === "finished") {
    requestAnimationFrame(syncVirtualTableHeight);
  }
});

// Redraw Google Charts and re-fit virtualized tables on viewport resize.
let resizeTimer = null;
window.addEventListener("resize", () => {
  syncVirtualTableHeight();
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => {
    syncVirtualTableHeight();
    document.querySelectorAll("google-chart").forEach((chart) => {
      if (typeof chart.redraw === "function") {
        chart.redraw();
      }
    });
  }, 150);
});
```

---

## 6.4 SAP Horizon Layout & Styling

The stylesheet aligns with SAP Horizon design tokens (clean neutral canvas `#f5f6f7`, crisp elevation cards, tabular financial numerals `font-variant-numeric: tabular-nums`, and color swatches for categories).

```css web/src/styles.css
:root {
  --fin-bg: #f5f6f7;
  --fin-surface: #ffffff;
  --fin-border: #d9e0e6;
  --fin-text: #1d2d3e;
  --fin-muted: #556b82;
  --fin-accent: #0a6ed1;
  --fin-positive: #107e3e;
  --fin-negative: #bb0000;
}

* {
  box-sizing: border-box;
}

body {
  margin: 0;
  font-family: "72", -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  background-color: var(--fin-bg);
  color: var(--fin-text);
  line-height: 1.45;
}

.fin-page {
  max-width: 1400px;
  margin: 0 auto;
  padding: 1rem 1.25rem 1.25rem;
}

.fin-nav {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  padding: 0.75rem 1rem;
  background: var(--fin-surface);
  border-bottom: 1px solid var(--fin-border);
}

.fin-nav-spacer {
  flex: 1;
}

.fin-filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 0.75rem;
  align-items: flex-end;
  padding: 0.9rem 1rem;
  margin-bottom: 1rem;
  background: var(--fin-surface);
  border: 1px solid var(--fin-border);
  border-radius: 0.75rem;
}

.fin-field {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.fin-field label,
.fin-field ui5-label {
  font-size: 0.78rem;
  color: var(--fin-muted);
  font-weight: 600;
}

.fin-date-input,
.fin-native-select,
.fin-native-input,
.fin-color-input {
  height: 2.25rem;
  padding: 0 0.6rem;
  border: 1px solid #89919a;
  border-radius: 0.35rem;
  background: #fff;
  color: var(--fin-text);
  font-size: 0.875rem;
}

.fin-color-input {
  width: 3.2rem;
  padding: 0.15rem;
  cursor: pointer;
}

ui5-table-cell .fin-native-select {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  text-overflow: ellipsis;
}

.fin-flash {
  margin-bottom: 1rem;
}

.fin-kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
  gap: 0.9rem;
  margin-bottom: 1.1rem;
}

.fin-kpi-body {
  padding: 0.9rem 1rem 1rem;
}

.fin-kpi-value {
  font-size: 1.65rem;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  margin: 0.15rem 0;
}

.fin-kpi-sub {
  font-size: 0.8rem;
  color: var(--fin-muted);
}

.fin-charts-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(420px, 1fr));
  gap: 1rem;
  margin-bottom: 1.1rem;
}

.fin-chart-box {
  padding: 0.5rem 1rem 1rem;
  min-height: 320px;
}

.fin-chart-box google-chart {
  width: 100%;
  height: 300px;
  display: block;
}

.fin-two-col {
  display: grid;
  grid-template-columns: 1fr 1.15fr;
  gap: 1rem;
  align-items: start;
}

@media (max-width: 980px) {
  .fin-two-col,
  .fin-charts-grid {
    grid-template-columns: 1fr;
  }
}

.fin-card-body {
  padding: 0.75rem 1rem 1rem;
}

.fin-num {
  font-variant-numeric: tabular-nums;
  text-align: right;
  white-space: nowrap;
}

.fin-spend {
  color: var(--fin-text);
  font-weight: 600;
}

.fin-credit {
  color: var(--fin-positive);
  font-weight: 600;
}

.fin-swatch {
  display: inline-block;
  width: 11px;
  height: 11px;
  border-radius: 3px;
  margin-right: 0.45rem;
  vertical-align: middle;
  flex-shrink: 0;
}

.fin-tree-cell {
  display: flex;
  align-items: center;
  gap: 0.35rem;
}

.fin-tree-link {
  background: none;
  border: none;
  padding: 0.15rem 0.25rem;
  color: var(--fin-accent);
  font: inherit;
  font-weight: 600;
  cursor: pointer;
  text-align: left;
  border-radius: 0.25rem;
}

.fin-tree-link:hover {
  text-decoration: underline;
  background: rgba(10, 110, 209, 0.08);
}

.fin-row-selected {
  background-color: rgba(10, 110, 209, 0.09);
}

.fin-table-wrap {
  overflow-x: auto;
}

.fin-virtual-table {
  height: var(--fin-tx-table-height, clamp(420px, calc(100dvh - 300px), 2400px));
}

.fin-virtual-table-dash {
  height: clamp(420px, 55dvh, 760px);
}

.fin-virtual-table ui5-table-cell,
.fin-virtual-table-dash ui5-table-cell {
  overflow: hidden;
}

.fin-vcell-ellipsis {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.fin-split-card {
  margin-bottom: 1rem;
  border: 2px solid var(--fin-accent);
  border-radius: 0.75rem;
}

.fin-split-row {
  display: grid;
  grid-template-columns: 2fr 1fr 1.5fr auto;
  gap: 0.5rem;
  align-items: center;
  margin-bottom: 0.5rem;
}

.fin-actions-inline {
  display: flex;
  flex-wrap: wrap;
  gap: 0.4rem;
  align-items: center;
}

.fin-form-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.75rem;
  align-items: flex-end;
}

.fin-empty {
  padding: 1.5rem;
  text-align: center;
  color: var(--fin-muted);
}

.fin-transfer-row {
  opacity: 0.65;
}

.fin-muted {
  color: var(--fin-muted);
  font-size: 0.82rem;
}

.fin-upload-box {
  border: 2px dashed var(--fin-border);
  border-radius: 0.75rem;
  padding: 1.5rem;
  background: #fafbfc;
  display: flex;
  flex-direction: column;
  gap: 0.9rem;
}

/* High-performance native SAP Horizon data table for large transaction & itemized lists */
.fin-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.875rem;
  color: var(--fin-text);
}

.fin-table thead th {
  text-align: left;
  font-size: 0.78rem;
  font-weight: 600;
  color: var(--fin-muted);
  background: #f5f6f7;
  padding: 0.6rem 0.75rem;
  border-bottom: 1px solid var(--fin-border);
  white-space: nowrap;
}

.fin-table tbody td {
  padding: 0.55rem 0.75rem;
  border-bottom: 1px solid #eaecef;
  vertical-align: middle;
}

.fin-table tbody tr:hover {
  background-color: #f7f9fb;
}

.fin-badge {
  display: inline-block;
  padding: 0.1rem 0.45rem;
  border-radius: 0.25rem;
  font-size: 0.72rem;
  font-weight: 700;
  letter-spacing: 0.02em;
  line-height: 1.4;
  vertical-align: middle;
}

.fin-badge-lloyds {
  background: #e8f5e9;
  color: #107e3e;
  border: 1px solid #b7dfc0;
}

.fin-badge-barclays {
  background: #e5f3ff;
  color: #0057a3;
  border: 1px solid #b3d7f7;
}

.fin-badge-amex {
  background: #eaf4f8;
  color: #0c5e7d;
  border: 1px solid #b8dce9;
}

.fin-badge-transfer {
  background: #fff3e0;
  color: #a95200;
  border: 1px solid #f5cba0;
  margin-left: 0.35rem;
}

.fin-badge-split {
  background: #f1eafb;
  color: #5d36a3;
  border: 1px solid #d5c2f2;
}

.fin-btn {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  height: 2rem;
  padding: 0 0.65rem;
  border: 1px solid transparent;
  border-radius: 0.35rem;
  background: transparent;
  color: var(--fin-accent);
  font: inherit;
  font-size: 0.82rem;
  font-weight: 600;
  cursor: pointer;
  white-space: nowrap;
}

.fin-btn:hover:not(:disabled) {
  background: rgba(10, 110, 209, 0.08);
  border-color: rgba(10, 110, 209, 0.25);
}

.fin-btn:disabled {
  opacity: 0.45;
  cursor: default;
}

.fin-btn-attention {
  background: #fff3e0;
  color: #a95200;
  border-color: #f0b27a;
}

.fin-btn-attention:hover:not(:disabled) {
  background: #ffe8c2;
  border-color: #e69d5a;
}

.fin-pager {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  padding: 0.6rem 0.25rem;
  font-size: 0.84rem;
  color: var(--fin-muted);
}

.fin-pager-controls {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}

.fin-load-more {
  padding: 0.85rem 1rem;
  text-align: center;
  color: var(--fin-muted);
  font-size: 0.84rem;
  border-top: 1px dashed var(--fin-border);
}
```

---

## 6.5 Embedding Compiled Assets into Go

`internal/static/static.go` embeds everything `esbuild` writes into `internal/static/dist/` so the resulting `./fin` executable needs zero external static files on disk.

```go internal/static/static.go
package static

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var distFS embed.FS

// HTTPFileSystem exposes the embedded esbuild output directory for http.FileServer.
func HTTPFileSystem() http.FileSystem {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("embedded static dist missing: " + err.Error())
	}
	return http.FS(sub)
}
```

---

## 6.6 Compiled `quicktemplate` Views

Fin renders HTML using **`quicktemplate`** (`github.com/valyala/quicktemplate`), which compiles `.qtpl` templates into strongly typed, zero-reflection Go code (`*.qtpl.go`) via `go tool qtc -dir internal/web`. Compared to Go's standard `html/template`, `quicktemplate` renders 50–1,000 transaction rows **45×–75× faster** with ~280× fewer allocations while automatically HTML-escaping every `{%s ... %}` expression and catching template field typos at Go compile time rather than at runtime.

### Outer Document Shell (`layout.qtpl`)

The outer shell loads our single embedded stylesheet (`/static/styles.css`) and ES module bundle (`/static/app.js`) and embeds `App(data)` directly into the same output stream.

```html internal/web/layout.qtpl
{% func Layout(data PageData) %}<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Fin — Literate Personal Finance</title>
  <link rel="stylesheet" href="/static/styles.css" />
  <script type="module" src="/static/app.js"></script>
</head>
<body>
  {%= App(data) %}
</body>
</html>
{% endfunc %}
```

### Complete Regenerated Application Shell (`app.qtpl`)

Every Datastar SSE response patches `<div id="app">...</div>` in its entirety. Because Brotli compresses the HTML stream heavily and Datastar morphs DOM nodes in place, every KPI card, UI5 table, category tree, split editor, and `<google-chart>` remains permanently synchronized.

```html internal/web/app.qtpl
{% import (
	"strings"
	"fin/internal/store"
) %}

{% func App(data PageData) %}<div id="app" data-signals__ifmissing="{%s data.SignalsJSON %}">
  <ui5-shellbar
    id="fin-shellbar"
    primary-title="Fin"
    secondary-title="Personal Finance · Lloyds, Barclays &amp; Amex · Datastar + Brotli">
  </ui5-shellbar>

  <nav class="fin-nav">
    <ui5-button
      id="nav-dashboard"
      accessible-role="Button"
      icon="bar-chart"
      design="{% if data.Signals.Tab == "dashboard" %}Emphasized{% else %}Transparent{% endif %}"
      data-on:click="$tab = 'dashboard'; $dashRangeFirst = 0; $dashRangeLast = 24; @get('/app')">
      Dashboard &amp; Reports
    </ui5-button>
    <ui5-button
      id="nav-transactions"
      accessible-role="Button"
      icon="list"
      design="{% if data.Signals.Tab == "transactions" %}Emphasized{% else %}Transparent{% endif %}"
      data-on:click="$tab = 'transactions'; $txRangeFirst = 0; $txRangeLast = 32; @get('/app')">
      Transactions ({%d data.TxTotalCount %})
    </ui5-button>
    <ui5-button
      id="nav-categories"
      accessible-role="Button"
      icon="tree"
      design="{% if data.Signals.Tab == "categories" %}Emphasized{% else %}Transparent{% endif %}"
      data-on:click="$tab = 'categories'; @get('/app')">
      Categories ({%d len(data.Categories) %})
    </ui5-button>
    <ui5-button
      id="nav-rules"
      accessible-role="Button"
      icon="action-settings"
      design="{% if data.Signals.Tab == "rules" %}Emphasized{% else %}Transparent{% endif %}"
      data-on:click="$tab = 'rules'; @get('/app')">
      Rules ({%d len(data.Rules) %})
    </ui5-button>
    <ui5-button
      id="nav-import"
      accessible-role="Button"
      icon="upload"
      design="{% if data.Signals.Tab == "import" %}Emphasized{% else %}Transparent{% endif %}"
      data-on:click="$tab = 'import'; @get('/app')">
      Import CSV
    </ui5-button>

    <div class="fin-nav-spacer"></div>
    {% if data.Report.UncategorizedCount > 0 %}
    <ui5-tag id="nav-uncat-tag" design="Set2" color-scheme="2">
      {%d data.Report.UncategorizedCount %} Uncategorized
    </ui5-tag>
    {% endif %}
  </nav>

  <main class="fin-page">
    {% if data.Flash != nil %}
    <div id="fin-flash" class="fin-flash">
      <ui5-message-strip id="fin-flash-strip-{%dl data.RenderSeq %}" design="{%s data.Flash.Design %}" hide-close-button>
        {%s data.Flash.Text %}
      </ui5-message-strip>
    </div>
    {% endif %}

    <<<qtpl global filter bar>>>

    {% if data.Signals.Tab == "dashboard" %}
    <div id="view-dashboard">
      <<<qtpl dashboard view>>>
    </div>
    {% elseif data.Signals.Tab == "transactions" %}
    <div id="view-transactions">
      <<<qtpl transactions view>>>
    </div>
    {% elseif data.Signals.Tab == "categories" %}
    <div id="view-categories">
      <<<qtpl categories view>>>
    </div>
    {% elseif data.Signals.Tab == "rules" %}
    <div id="view-rules">
      <<<qtpl rules view>>>
    </div>
    {% elseif data.Signals.Tab == "import" %}
    <div id="view-import">
      <<<qtpl import view>>>
    </div>
    {% endif %}
  </main>
</div>{% endfunc %}
```

### Global Filter Bar

Displayed on Dashboard and Transactions views so the user can slice reports and ledger entries by date range, account, or category subtree.

```html "qtpl global filter bar"
{% if data.Signals.Tab == "dashboard" || data.Signals.Tab == "transactions" %}
<section class="fin-filter-bar">
  <div class="fin-field">
    <ui5-label for="filter-from">From Date</ui5-label>
    <input id="filter-from" type="date" class="fin-date-input"
      data-bind="dateFrom"
      data-on:change="$txRangeFirst = 0; $txRangeLast = 32; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('tx-virtualizer')?.reset(); document.getElementById('dash-virtualizer')?.reset(); @get('/app')" />
  </div>

  <div class="fin-field">
    <ui5-label for="filter-to">To Date</ui5-label>
    <input id="filter-to" type="date" class="fin-date-input"
      data-bind="dateTo"
      data-on:change="$txRangeFirst = 0; $txRangeLast = 32; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('tx-virtualizer')?.reset(); document.getElementById('dash-virtualizer')?.reset(); @get('/app')" />
  </div>

  <div class="fin-field">
    <ui5-label for="filter-account">Account</ui5-label>
    <select id="filter-account" class="fin-native-select"
      data-bind="accountId"
      data-on:change="$txRangeFirst = 0; $txRangeLast = 32; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('tx-virtualizer')?.reset(); document.getElementById('dash-virtualizer')?.reset(); @get('/app')">
      <option value="0"{% if int64(data.Signals.AccountID) == 0 %} selected{% endif %}>All Accounts</option>
      {% for _, acct := range data.Accounts %}
      <option value="{%dl acct.ID %}"{% if acct.ID == int64(data.Signals.AccountID) %} selected{% endif %}>{%s acct.Name %}</option>
      {% endfor %}
    </select>
  </div>

  <div class="fin-field">
    <ui5-label for="filter-category">Category Focus (Subtree)</ui5-label>
    <select id="filter-category" class="fin-native-select"
      data-bind="categoryId"
      data-on:change="$txRangeFirst = 0; $txRangeLast = 32; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('tx-virtualizer')?.reset(); document.getElementById('dash-virtualizer')?.reset(); @get('/app')">
      <option value="0"{% if int64(data.Signals.CategoryID) == 0 %} selected{% endif %}>All Categories (Top-Level)</option>
      {% for _, opt := range data.Report.CategoryOptions %}
      <option value="{%dl opt.ID %}"{% if opt.ID == int64(data.Signals.CategoryID) %} selected{% endif %}>{%s opt.FullPath %}</option>
      {% endfor %}
    </select>
  </div>

  {% if data.Signals.Tab == "transactions" %}
  <div class="fin-field">
    <ui5-label for="filter-search">Search Description</ui5-label>
    <input id="filter-search" type="search" class="fin-native-input"
      placeholder="e.g. Tesco, Octopus..."
      data-bind="search"
      data-on:input__debounce.250ms="$txRangeFirst = 0; $txRangeLast = 32; document.getElementById('tx-virtualizer')?.reset(); @get('/app')" />
  </div>
  <ui5-checkbox
    id="filter-uncategorized"
    text="Uncategorized only"
    {% if data.Signals.UncategorizedOnly %}checked{% endif %}
    data-on:change="$uncategorizedOnly = evt.target.checked; $txRangeFirst = 0; $txRangeLast = 32; document.getElementById('tx-virtualizer')?.reset(); @get('/app')">
  </ui5-checkbox>
  <ui5-checkbox
    id="filter-transfers"
    text="Show transfers"
    {% if data.Signals.IncludeTransfers %}checked{% endif %}
    data-on:change="$includeTransfers = evt.target.checked; $txRangeFirst = 0; $txRangeLast = 32; document.getElementById('tx-virtualizer')?.reset(); @get('/app')">
  </ui5-checkbox>
  {% endif %}

  <ui5-button id="btn-reset-filters" accessible-role="Button" design="Transparent" icon="refresh"
    data-on:click="$dateFrom = ''; $dateTo = ''; $accountId = 0; $categoryId = 0; $search = ''; $uncategorizedOnly = false; $includeTransfers = true; $txSortBy = 'date'; $txSortDir = 'desc'; $txRangeFirst = 0; $txRangeLast = 32; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('tx-virtualizer')?.reset(); document.getElementById('dash-virtualizer')?.reset(); @get('/app')">
    Reset Filters
  </ui5-button>
</section>
{% endif %}
```

### Dashboard & Reports View (KPIs, Google Charts, Tree Roll-Up & Itemized Costs)

```html "qtpl dashboard view"
{% if len(data.Accounts) == 0 && data.Report.TotalSpendPence == 0 && data.Report.TotalCreditsPence == 0 %}
<ui5-card>
  <ui5-card-header slot="header" title-text="Welcome to Fin" subtitle-text="Import your Lloyds Bank, Barclays Bank, or American Express UK CSV statements to get started"></ui5-card-header>
  <div class="fin-card-body">
    <p>No transactions have been imported yet. Upload a CSV export or load our realistic UK sample dataset (Lloyds Current Account + Barclays Current Account + American Express UK) to explore tree roll-ups, splits, rules, and Google Charts.</p>
    <div class="fin-actions-inline">
      <ui5-button design="Emphasized" icon="upload" data-on:click="$tab = 'import'; @get('/app')">
        Go to CSV Import
      </ui5-button>
      <ui5-button design="Default" icon="money-bills" data-on:click="@post('/import/sample')">
        Load Sample UK Statements
      </ui5-button>
    </div>
  </div>
</ui5-card>
{% else %}

<section class="fin-kpi-grid">
  <ui5-card>
    <ui5-card-header slot="header" title-text="Total Spending" subtitle-text="Excludes transfers"></ui5-card-header>
    <div class="fin-kpi-body">
      <div class="fin-kpi-value">{%s store.FormatGBP(data.Report.TotalSpendPence) %}</div>
      <div class="fin-kpi-sub">Gross outflows across filtered accounts</div>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header" title-text="Credits &amp; Income" subtitle-text="Salary, refunds &amp; inflows"></ui5-card-header>
    <div class="fin-kpi-body">
      <div class="fin-kpi-value fin-credit">{%s store.FormatGBP(data.Report.TotalCreditsPence) %}</div>
      <div class="fin-kpi-sub">Net spend: {%s store.FormatGBP(data.Report.NetSpendPence) %}</div>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header" title-text="Uncategorized" subtitle-text="Needs classification"></ui5-card-header>
    <div class="fin-kpi-body">
      <div class="fin-kpi-value">{%s store.FormatGBP(data.Report.UncategorizedPence) %}</div>
      <div class="fin-kpi-sub">{%d data.Report.UncategorizedCount %} transaction(s)</div>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header" title-text="Transfers Excluded" subtitle-text="Avoids double-counting"></ui5-card-header>
    <div class="fin-kpi-body">
      <div class="fin-kpi-value">{%s store.FormatGBP(data.Report.TransfersPence) %}</div>
      <div class="fin-kpi-sub">{%d data.Report.TransfersCount %} transfer entry(s)</div>
    </div>
  </ui5-card>
</section>

<section class="fin-charts-grid">
  <ui5-card>
    <ui5-card-header slot="header" title-text="{%s data.Report.PieChartTitle %}" subtitle-text="Click any category in the table below to drill down"></ui5-card-header>
    <div class="fin-chart-box">
      <google-chart
        id="fin-pie-chart-{%dl data.RenderSeq %}"
        type="pie"
        data="{%s data.Report.PieChartDataJSON %}"
        options="{%s data.Report.PieChartOptionsJSON %}">
      </google-chart>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header" title-text="Monthly Spending vs. Credits (£)" subtitle-text="Chronological totals excluding transfers"></ui5-card-header>
    <div class="fin-chart-box">
      <google-chart
        id="fin-monthly-chart-{%dl data.RenderSeq %}"
        type="column"
        data="{%s data.Report.MonthlyChartDataJSON %}"
        options="{%s data.Report.MonthlyChartOptionsJSON %}">
      </google-chart>
    </div>
  </ui5-card>
</section>

<section class="fin-two-col">
  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Category Tree Totals"
      subtitle-text="Direct and rolled-up subtree costs">
      {% if data.Report.SelectedCategory != nil %}
      <ui5-button slot="action" design="Transparent"
        data-on:click="$categoryId = 0; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('dash-virtualizer')?.reset(); @get('/app')">
        Show All
      </ui5-button>
      {% endif %}
    </ui5-card-header>
    <div class="fin-card-body fin-table-wrap">
      <ui5-table id="tbl-dashboard-tree-{%dl data.RenderSeq %}" overflow-mode="Scroll">
        <ui5-table-header-row slot="headerRow">
          <ui5-table-header-cell><span>Category</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Items</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Direct</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Subtree Total</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Share</span></ui5-table-header-cell>
        </ui5-table-header-row>
        {% for _, node := range data.Report.FlatTree %}
        <ui5-table-row class="{% if node.Category.ID == int64(data.Signals.CategoryID) %}fin-row-selected{% endif %}">
          <ui5-table-cell>
            <div class="fin-tree-cell" style="padding-left: {%d node.Depth * 22 %}px;">
              <span class="fin-swatch" style="background: {%s node.Category.Color %};"></span>
              <button type="button" class="fin-tree-link"
                data-on:click="$categoryId = {%dl node.Category.ID %}; $dashRangeFirst = 0; $dashRangeLast = 24; document.getElementById('dash-virtualizer')?.reset(); @get('/app')">
                {%s node.Category.Name %}
              </button>
            </div>
          </ui5-table-cell>
          <ui5-table-cell><span class="fin-num">{%d node.SubtreeCount %}</span></ui5-table-cell>
          <ui5-table-cell><span class="fin-num">{%s store.FormatGBP(node.DirectPence) %}</span></ui5-table-cell>
          <ui5-table-cell><span class="fin-num {% if node.SubtreePence < 0 %}fin-credit{% else %}fin-spend{% endif %}">{%s store.FormatGBP(node.SubtreePence) %}</span></ui5-table-cell>
          <ui5-table-cell><span class="fin-num">{%f.1 node.SharePct %}%</span></ui5-table-cell>
        </ui5-table-row>
        {% endfor %}
      </ui5-table>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header"
      title-text="{% if data.Report.SelectedCategory != nil %}Itemized Costs: {%s data.Report.SelectedCategory.FullPath %}{% else %}Itemized Costs: All Categorized Entries{% endif %}"
      subtitle-text="{%d len(data.Report.SelectedItems) %} line item(s) · Total: {%s store.FormatGBP(data.Report.SelectedItemsTotalPence) %}">
    </ui5-card-header>
    <div class="fin-card-body fin-table-wrap">
      {% if data.DashItemsTotal == 0 %}
      <div class="fin-empty">No categorized items in this selection. Assign categories in the Transactions tab.</div>
      {% else %}
      {%= DashItemsTable(data) %}
      {% endif %}
    </div>
  </ui5-card>
</section>
{% endif %}
```

### Transactions Ledger & Inline Multi-Category Split Editor

```html "qtpl transactions view"
{% if data.SplitTransaction != nil %}
<ui5-card class="fin-split-card">
  <ui5-card-header slot="header"
    title-text="Split Transaction Across Categories"
    subtitle-text="{%s data.SplitTransaction.TxDate %} · {%s data.SplitTransaction.Description %} · Total: {%s store.FormatGBP(data.SplitTransaction.AmountPence) %}">
    <ui5-button slot="action" design="Transparent" icon="decline"
      data-on:click="@post('/transactions/split/close')">
      Close
    </ui5-button>
  </ui5-card-header>
  <div class="fin-card-body">
    {% for i, row := range data.Signals.SplitRows %}
    <div class="fin-split-row">
      <select class="fin-native-select"
        data-on:change="$splitRows[{%d i %}].categoryId = Number(evt.target.value)">
        <option value="0">-- Choose category --</option>
        {% for _, opt := range data.Report.CategoryOptions %}
        <option value="{%dl opt.ID %}"{% if opt.ID == int64(row.CategoryID) %} selected{% endif %}>{%s opt.FullPath %}</option>
        {% endfor %}
      </select>

      <input type="text" class="fin-native-input fin-num"
        placeholder="0.00"
        value="{%s row.Amount %}"
        data-on:input="$splitRows[{%d i %}].amount = evt.target.value" />

      <input type="text" class="fin-native-input"
        placeholder="Optional item memo (e.g. cleaning supplies)"
        value="{%s row.Memo %}"
        data-on:input="$splitRows[{%d i %}].memo = evt.target.value" />

      <ui5-button design="Transparent" icon="delete"
        data-on:click="@post('/transactions/split/remove-row/{%d i %}')">
      </ui5-button>
    </div>
    {% endfor %}

    <div class="fin-actions-inline" style="margin-top: 0.75rem;">
      <ui5-button design="Default" icon="add"
        data-on:click="@post('/transactions/split/add-row')">
        Add Split Line
      </ui5-button>
      <ui5-button design="Emphasized" icon="accept"
        data-on:click="@post('/transactions/split/save')">
        Save Split Allocations
      </ui5-button>
      <span class="fin-muted">
        Target total: <strong>{%s store.FormatGBP(data.SplitTransaction.AmountPence) %}</strong>
        (split lines must sum to the exact penny).
      </span>
    </div>
  </div>
</ui5-card>
{% endif %}

<ui5-card>
  <ui5-card-header slot="header"
    title-text="Transactions Ledger"
    subtitle-text="Assign categories inline, split receipts across categories, or mark inter-account transfers">
    <ui5-button slot="action" design="Default" icon="action-settings"
      data-on:click="@post('/rules/apply')">
      Apply Rules to Uncategorized
    </ui5-button>
  </ui5-card-header>
  <div class="fin-card-body fin-table-wrap">
    {% if data.TxTotalCount == 0 %}
    <div class="fin-empty">No transactions match the current filter.</div>
    {% else %}
    {%= TxTable(data) %}
    {% endif %}
  </div>
</ui5-card>
```

### Virtualized Table Views (`tx_rows.qtpl` & `dash_item_rows.qtpl`)

Both the Transactions Ledger (`TxTable`) and Dashboard Itemized Costs (`DashItemsTable`) use `<ui5-table-virtualizer>` to keep browser DOM size constant regardless of how many thousands of transactions live in SQLite. Here is how UI5's virtualizer, Datastar's morph engine, and Go's SQL `LIMIT`/`OFFSET` window collaborate on scroll:

```mermaid
sequenceDiagram
    participant U as User Scroll / Scrub
    participant V as ui5-table-virtualizer
    participant D as Datastar (Browser)
    participant G as Go Server (SQLite + qtc)

    Note over V: Sets #rows height = rowCount * 60px
    U->>V: Scrolls to row 500 (scrollTop = 30,000px)
    V->>D: Fires range-change { first: 497, last: 515 }
    alt Inside already-fetched buffer ($txRangeFirst..$txRangeLast)
        Note over D: Zero network requests (60fps native scroll)
    else Outside buffer
        D->>G: GET /transactions/range?first=497&last=515 (signals)
        G->>G: Buffer +-4 rows -> SQL LIMIT 26 OFFSET 493
        G-->>D: SSE PatchElements(#tbl-transactions) + PatchSignals(493, 519)
        Note over D,V: Recycled #tx-vslot-0..N update position="493..518" in place
        Note over V: Table updates #spacer transform: translateY(493 * 60px)
    end
```

Three subtle engineering details make this work smoothly without glitches:

1. **Recycled Slot IDs (`id="tx-vslot-0"` .. `N`)**: Instead of assigning transaction-specific IDs to `<ui5-table-row>`, each visible slot keeps a stable positional ID while its `position` attribute shifts (`position="493"`, `position="494"`, ...). Datastar's morph reuses the exact same `<ui5-table-row>`, `<ui5-table-cell>`, `<ui5-tag>`, and `<ui5-button>` Shadow DOM elements in place—eliminating expensive Custom Element destroy/recreate churn during fast scrolling.
2. **Transaction-Keyed `<select>` Controls (`id="tx-cat-{tx.ID}"`)**: Native `<select>` elements track a browser-internal "dirty selection" flag once interacted with. Keying the `<select>` by `tx.ID` ensures Datastar swaps the lightweight native `<select>` cleanly whenever a slot is recycled to a different transaction, while still recycling all surrounding UI5 Web Components.
3. **Fixed Row Height (`row-height="60"`) & Ellipsis Clipping**: `TableVirtualizer` positions `#spacer` via `firstRow.position * rowHeight`, so every row must have a uniform `60px` height. Applying `.fin-vcell-ellipsis` keeps long descriptions and multi-allocation split summaries neatly clipped to one/two lines inside the ledger while the full breakdown remains editable in the inline Split Editor above the table.

```html internal/web/tx_rows.qtpl
{% import (
	"strings"
	"fin/internal/store"
) %}

{% func TxTable(data PageData) %}<ui5-table id="tbl-transactions" overflow-mode="Scroll" class="fin-virtual-table">
  <ui5-table-virtualizer
    id="tx-virtualizer"
    slot="features"
    row-count="{%d data.TxTotalCount %}"
    row-height="60"
    extra-rows="3"
    data-on:range-change="if (evt.detail.first < $txRangeFirst || evt.detail.last > $txRangeLast) { $txRangeFirst = evt.detail.first; $txRangeLast = evt.detail.last; @get('/transactions/range?first=' + evt.detail.first + '&amp;last=' + evt.detail.last); }">
  </ui5-table-virtualizer>
  <ui5-table-header-row id="tx-header-row" slot="headerRow" sticky>
    <ui5-table-header-cell
      id="col-tx-date"
      width="125px"
      interactive
      sort-indicator="{% if data.Signals.TxSortBy == "date" %}{% if data.Signals.TxSortDir == "asc" %}Ascending{% else %}Descending{% endif %}{% else %}None{% endif %}"
      data-on:header-click="$txSortDir = ($txSortBy === 'date' && $txSortDir === 'desc') ? 'asc' : 'desc'; $txSortBy = 'date'; $txRangeFirst = 0; $txRangeLast = 32; document.getElementById('tx-virtualizer')?.reset(); @get('/app')">
      <span>Date</span>
    </ui5-table-header-cell>
    <ui5-table-header-cell width="190px"><span>Account</span></ui5-table-header-cell>
    <ui5-table-header-cell min-width="240px"><span>Description</span></ui5-table-header-cell>
    <ui5-table-header-cell
      id="col-tx-amount"
      width="120px"
      interactive
      sort-indicator="{% if data.Signals.TxSortBy == "amount" %}{% if data.Signals.TxSortDir == "asc" %}Ascending{% else %}Descending{% endif %}{% else %}None{% endif %}"
      data-on:header-click="$txSortDir = ($txSortBy === 'amount' && $txSortDir === 'desc') ? 'asc' : 'desc'; $txSortBy = 'amount'; $txRangeFirst = 0; $txRangeLast = 32; document.getElementById('tx-virtualizer')?.reset(); @get('/app')">
      <span>Amount</span>
    </ui5-table-header-cell>
    <ui5-table-header-cell width="280px"><span>Category / Split</span></ui5-table-header-cell>
    <ui5-table-header-cell width="210px"><span>Actions</span></ui5-table-header-cell>
  </ui5-table-header-row>
  {% for i, tx := range data.Transactions %}
  <ui5-table-row id="tx-vslot-{%d i %}" position="{%d data.TxRangeFirst + i %}" data-tx-id="{%dl tx.ID %}" class="{% if tx.IsTransfer %}fin-transfer-row{% endif %}">
    <ui5-table-cell><span class="fin-num">{%s tx.TxDate %}</span></ui5-table-cell>
    <ui5-table-cell>
      <div class="fin-vcell-ellipsis">
        <ui5-tag design="Set2" color-scheme="{% if tx.Institution == "lloyds" %}8{% elseif tx.Institution == "barclays" %}5{% else %}6{% endif %}">
          {%s strings.ToUpper(tx.Institution) %}
        </ui5-tag>
        <div class="fin-muted fin-vcell-ellipsis">{%s tx.AccountName %}</div>
      </div>
    </ui5-table-cell>
    <ui5-table-cell>
      <div class="fin-vcell-ellipsis">
        <strong>{%s tx.Description %}</strong>
        {% if tx.IsTransfer %}<ui5-tag design="Set2" color-scheme="1">Transfer / Ignored</ui5-tag>{% endif %}
        {% if tx.TxType != "" %}<div class="fin-muted fin-vcell-ellipsis">{%s tx.TxType %}{% if tx.Reference != "" %} · Ref {%s tx.Reference %}{% endif %}</div>{% endif %}
      </div>
    </ui5-table-cell>
    <ui5-table-cell>
      <span class="fin-num {% if tx.AmountPence < 0 %}fin-credit{% else %}fin-spend{% endif %}">
        {%s store.FormatGBP(tx.AmountPence) %}
      </span>
    </ui5-table-cell>
    <ui5-table-cell>
      {% if tx.IsSplit() %}
      <div class="fin-vcell-ellipsis">
        <ui5-tag design="Set2" color-scheme="5">Split ({%d len(tx.Allocations) %})</ui5-tag>
        <span class="fin-muted">{% for j, a := range tx.Allocations %}{% if j > 0 %} · {% endif %}{%s a.CategoryName %}: {%s store.FormatGBP(a.AmountPence) %}{% endfor %}</span>
      </div>
      {% else %}
      {% code singleID := tx.SingleCategoryID() %}
      <select id="tx-cat-{%dl tx.ID %}" class="fin-native-select"
        data-on:change="@post('/transactions/{%dl tx.ID %}/category?categoryId=' + evt.target.value)">
        <option value="0"{% if singleID == 0 %} selected{% endif %}>-- Uncategorized --</option>
        {% for _, opt := range data.Report.CategoryOptions %}
        <option value="{%dl opt.ID %}"{% if opt.ID == singleID %} selected{% endif %}>{%s opt.FullPath %}</option>
        {% endfor %}
      </select>
      {% endif %}
    </ui5-table-cell>
    <ui5-table-cell>
      <div class="fin-actions-inline">
        <ui5-button design="Transparent" icon="split"
          data-on:click="@post('/transactions/{%dl tx.ID %}/split/open')">
          Split
        </ui5-button>
        <ui5-button design="{% if tx.IsTransfer %}Attention{% else %}Transparent{% endif %}"
          data-on:click="@post('/transactions/{%dl tx.ID %}/transfer')">
          {% if tx.IsTransfer %}Unmark Transfer{% else %}Transfer{% endif %}
        </ui5-button>
      </div>
    </ui5-table-cell>
  </ui5-table-row>
  {% endfor %}
</ui5-table>{% endfunc %}
```

```html internal/web/dash_item_rows.qtpl
{% import "fin/internal/store" %}

{% func DashItemsTable(data PageData) %}<ui5-table id="tbl-dashboard-items" overflow-mode="Scroll" class="fin-virtual-table-dash">
  <ui5-table-virtualizer
    id="dash-virtualizer"
    slot="features"
    row-count="{%d data.DashItemsTotal %}"
    row-height="60"
    extra-rows="3"
    data-on:range-change="if (evt.detail.first < $dashRangeFirst || evt.detail.last > $dashRangeLast) { $dashRangeFirst = evt.detail.first; $dashRangeLast = evt.detail.last; @get('/dashboard/items/range?first=' + evt.detail.first + '&amp;last=' + evt.detail.last); }">
  </ui5-table-virtualizer>
  <ui5-table-header-row id="dash-items-header-row" slot="headerRow" sticky>
    <ui5-table-header-cell width="110px"><span>Date</span></ui5-table-header-cell>
    <ui5-table-header-cell min-width="200px"><span>Item / Merchant</span></ui5-table-header-cell>
    <ui5-table-header-cell width="180px"><span>Category</span></ui5-table-header-cell>
    <ui5-table-header-cell width="110px"><span>Cost</span></ui5-table-header-cell>
  </ui5-table-header-row>
  {% for i, item := range data.DashItems %}
  <ui5-table-row id="dash-vslot-{%d i %}" position="{%d data.DashRangeFirst + i %}">
    <ui5-table-cell><span class="fin-num">{%s item.TxDate %}</span></ui5-table-cell>
    <ui5-table-cell>
      <div class="fin-vcell-ellipsis">
        <strong>{%s item.Description %}</strong>
        {% if item.IsSplit %}<ui5-tag design="Set2" color-scheme="5">Split</ui5-tag>{% endif %}
        <div class="fin-muted fin-vcell-ellipsis">{% if item.Memo != "" %}{%s item.Memo %} · {% endif %}{%s item.AccountName %}</div>
      </div>
    </ui5-table-cell>
    <ui5-table-cell>
      <div class="fin-vcell-ellipsis">
        <span class="fin-swatch" style="background: {%s item.CategoryColor %};"></span>{%s item.CategoryPath %}
      </div>
    </ui5-table-cell>
    <ui5-table-cell>
      <span class="fin-num {% if item.AmountPence < 0 %}fin-credit{% else %}fin-spend{% endif %}">{%s store.FormatGBP(item.AmountPence) %}</span>
    </ui5-table-cell>
  </ui5-table-row>
  {% endfor %}
</ui5-table>{% endfunc %}
```

Notice that inside `TxRows` we compute `singleID := tx.SingleCategoryID()` once before ranging over `data.Report.CategoryOptions` so each row's inline `<select>` cleanly marks the transaction's currently assigned category with zero reflection or repeated method calls.

### Categories Tree Management View

```html "qtpl categories view"
<div class="fin-two-col">
  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Create Category or Sub-Category"
      subtitle-text="Build an arbitrarily deep spending hierarchy">
    </ui5-card-header>
    <div class="fin-card-body">
      <div class="fin-form-row">
        <div class="fin-field" style="flex: 1; min-width: 180px;">
          <ui5-label for="new-cat-name">Category Name</ui5-label>
          <input id="new-cat-name" type="text" class="fin-native-input"
            placeholder="e.g. Organic Groceries"
            data-bind="newCatName"
            data-on:keydown="evt.key === 'Enter' && @post('/categories')" />
        </div>

        <div class="fin-field" style="flex: 1; min-width: 180px;">
          <ui5-label for="new-cat-parent">Parent Category</ui5-label>
          <select id="new-cat-parent" class="fin-native-select"
            data-bind="newCatParentId">
            <option value="0"{% if int64(data.Signals.NewCatParentID) == 0 %} selected{% endif %}>None (Top-Level Root)</option>
            {% for _, opt := range data.Report.CategoryOptions %}
            <option value="{%dl opt.ID %}"{% if opt.ID == int64(data.Signals.NewCatParentID) %} selected{% endif %}>{%s opt.FullPath %}</option>
            {% endfor %}
          </select>
        </div>

        <div class="fin-field">
          <ui5-label for="new-cat-color">Chart Colour</ui5-label>
          <input id="new-cat-color" type="color" class="fin-color-input"
            data-bind="newCatColor" />
        </div>

        <ui5-button id="btn-add-category" accessible-role="Button" design="Emphasized" icon="add"
          data-on:click="@post('/categories')">
          Add Category
        </ui5-button>
      </div>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Category Hierarchy"
      subtitle-text="Rename, reparent, recolor, or remove unused categories">
    </ui5-card-header>
    <div class="fin-card-body fin-table-wrap">
      {% if int64(data.Signals.EditCatID) > 0 %}
      <div class="fin-filter-bar" style="border-color: var(--fin-accent);">
        <div class="fin-field">
          <ui5-label>Edit Name</ui5-label>
          <input id="edit-cat-name" type="text" class="fin-native-input"
            data-bind="editCatName" />
        </div>
        <div class="fin-field">
          <ui5-label>Move Under Parent</ui5-label>
          <select id="edit-cat-parent" class="fin-native-select"
            data-bind="editCatParentId">
            <option value="0"{% if int64(data.Signals.EditCatParentID) == 0 %} selected{% endif %}>Top-Level Root</option>
            {% for _, opt := range data.Report.CategoryOptions %}
            <option value="{%dl opt.ID %}"{% if opt.ID == int64(data.Signals.EditCatParentID) %} selected{% endif %}>{%s opt.FullPath %}</option>
            {% endfor %}
          </select>
        </div>
        <div class="fin-field">
          <ui5-label>Colour</ui5-label>
          <input id="edit-cat-color" type="color" class="fin-color-input"
            data-bind="editCatColor" />
        </div>
        <ui5-button design="Emphasized" icon="accept"
          data-on:click="@post('/categories/{%dl int64(data.Signals.EditCatID) %}/save')">
          Save
        </ui5-button>
        <ui5-button design="Transparent" icon="decline"
          data-on:click="@post('/categories/edit/cancel')">
          Cancel
        </ui5-button>
      </div>
      {% endif %}

      <ui5-table id="tbl-categories-{%dl data.RenderSeq %}" overflow-mode="Scroll">
        <ui5-table-header-row slot="headerRow">
          <ui5-table-header-cell><span>Category Tree</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Subtree Cost</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Actions</span></ui5-table-header-cell>
        </ui5-table-header-row>
        {% for _, node := range data.Report.FlatTree %}
        <ui5-table-row>
          <ui5-table-cell>
            <div class="fin-tree-cell" style="padding-left: {%d node.Depth * 22 %}px;">
              <span class="fin-swatch" style="background: {%s node.Category.Color %};"></span>
              <strong>{%s node.Category.Name %}</strong>
              <span class="fin-muted">({%d node.SubtreeCount %})</span>
            </div>
          </ui5-table-cell>
          <ui5-table-cell><span class="fin-num">{%s store.FormatGBP(node.SubtreePence) %}</span></ui5-table-cell>
          <ui5-table-cell>
            <div class="fin-actions-inline">
              <ui5-button design="Transparent" icon="edit"
                data-on:click="@post('/categories/{%dl node.Category.ID %}/edit')">
                Edit
              </ui5-button>
              <ui5-button design="Transparent" icon="delete"
                data-on:click="@post('/categories/{%dl node.Category.ID %}/delete')">
                Delete
              </ui5-button>
            </div>
          </ui5-table-cell>
        </ui5-table-row>
        {% endfor %}
      </ui5-table>
    </div>
  </ui5-card>
</div>
```

### Auto-Categorization Rules View

```html "qtpl rules view"
<div class="fin-two-col">
  <ui5-card>
    <ui5-card-header slot="header"
      title-text="New Auto-Categorization Rule"
      subtitle-text="Automatically classify entries on CSV import or on demand">
    </ui5-card-header>
    <div class="fin-card-body">
      <div class="fin-form-row">
        <div class="fin-field" style="flex: 1; min-width: 200px;">
          <ui5-label for="rule-pattern">Description Pattern</ui5-label>
          <input id="rule-pattern" type="text" class="fin-native-input"
            placeholder="e.g. TESCO or PRET|COSTA"
            data-bind="rulePattern"
            data-on:keydown="evt.key === 'Enter' && @post('/rules')" />
        </div>

        <div class="fin-field">
          <ui5-label for="rule-inst">Institution</ui5-label>
          <select id="rule-inst" class="fin-native-select"
            data-bind="ruleInstitution">
            <option value=""{% if data.Signals.RuleInstitution == "" %} selected{% endif %}>Any</option>
            <option value="lloyds"{% if data.Signals.RuleInstitution == "lloyds" %} selected{% endif %}>Lloyds Bank</option>
            <option value="barclays"{% if data.Signals.RuleInstitution == "barclays" %} selected{% endif %}>Barclays Bank</option>
            <option value="amex"{% if data.Signals.RuleInstitution == "amex" %} selected{% endif %}>American Express</option>
          </select>
        </div>

        <div class="fin-field" style="flex: 1; min-width: 190px;">
          <ui5-label for="rule-cat">Assign Category</ui5-label>
          <select id="rule-cat" class="fin-native-select"
            data-bind="ruleCategoryId">
            <option value="0"{% if int64(data.Signals.RuleCategoryID) == 0 %} selected{% endif %}>None (Transfer Only)</option>
            {% for _, opt := range data.Report.CategoryOptions %}
            <option value="{%dl opt.ID %}"{% if opt.ID == int64(data.Signals.RuleCategoryID) %} selected{% endif %}>{%s opt.FullPath %}</option>
            {% endfor %}
          </select>
        </div>

        <div class="fin-field">
          <ui5-label for="rule-prio">Priority</ui5-label>
          <input id="rule-prio" type="number" class="fin-native-input" style="width: 5.5rem;"
            data-bind="rulePriority" />
        </div>
      </div>

      <div class="fin-actions-inline" style="margin-top: 0.75rem;">
        <ui5-checkbox id="rule-is-regex" text="Regular Expression"
          {% if data.Signals.RuleIsRegex %}checked{% endif %}
          data-on:change="$ruleIsRegex = evt.target.checked">
        </ui5-checkbox>
        <ui5-checkbox id="rule-mark-transfer" text="Mark as Transfer / Ignore"
          {% if data.Signals.RuleMarkTransfer %}checked{% endif %}
          data-on:change="$ruleMarkTransfer = evt.target.checked">
        </ui5-checkbox>
        <ui5-button design="Emphasized" icon="add" data-on:click="@post('/rules')">
          Add Rule
        </ui5-button>
      </div>
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Active Rules"
      subtitle-text="Evaluated in ascending priority order">
      <ui5-button slot="action" design="Emphasized" icon="accept"
        data-on:click="@post('/rules/apply')">
        Apply Rules Now
      </ui5-button>
    </ui5-card-header>
    <div class="fin-card-body fin-table-wrap">
      {% if len(data.Rules) == 0 %}
      <div class="fin-empty">No categorization rules defined yet.</div>
      {% else %}
      <ui5-table id="tbl-rules-{%dl data.RenderSeq %}" overflow-mode="Scroll">
        <ui5-table-header-row slot="headerRow">
          <ui5-table-header-cell><span>Prio</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Pattern</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Action</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Remove</span></ui5-table-header-cell>
        </ui5-table-header-row>
        {% for _, r := range data.Rules %}
        <ui5-table-row>
          <ui5-table-cell><span class="fin-num">{%d r.Priority %}</span></ui5-table-cell>
          <ui5-table-cell>
            <code>{%s r.Pattern %}</code>
            {% if r.IsRegex %}<ui5-tag design="Set2" color-scheme="3">Regex</ui5-tag>{% endif %}
            {% if r.Institution != "" %}<ui5-tag design="Set2" color-scheme="6">{%s strings.ToUpper(r.Institution) %}</ui5-tag>{% endif %}
          </ui5-table-cell>
          <ui5-table-cell>
            {% if r.MarkTransfer %}<ui5-tag design="Set2" color-scheme="1">Transfer</ui5-tag>{% endif %}
            {% if r.CategoryName != "" %}<span>{%s r.CategoryName %}</span>{% endif %}
          </ui5-table-cell>
          <ui5-table-cell>
            <ui5-button design="Transparent" icon="delete"
              data-on:click="@post('/rules/{%dl r.ID %}/delete')">
            </ui5-button>
          </ui5-table-cell>
        </ui5-table-row>
        {% endfor %}
      </ui5-table>
      {% endif %}
    </div>
  </ui5-card>
</div>
```

### CSV Import View (Lloyds Bank, Barclays Bank & American Express UK)

```html "qtpl import view"
<div class="fin-two-col">
  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Import Bank or Card CSV Statement"
      subtitle-text="Auto-detects Lloyds Bank UK (8-col), Barclays Bank UK (standard &amp; split), and American Express UK (basic &amp; extended)">
    </ui5-card-header>
    <div class="fin-card-body">
      <form class="fin-upload-box"
        enctype="multipart/form-data"
        data-on:submit__prevent="@post('/import', {contentType: 'form'})">
        <ui5-label for="csv-upload-input">Select a .csv file exported from Lloyds Internet Banking, Barclays Online Banking, or Amex Statements &amp; Activity</ui5-label>
        <input id="csv-upload-input" name="csvfile" type="file" accept=".csv,text/csv" required />
        <div class="fin-actions-inline">
          <ui5-button submits="true" design="Emphasized" icon="upload">
            Upload &amp; Import CSV
          </ui5-button>
          <ui5-button design="Default" icon="money-bills"
            data-on:click="@post('/import/sample')">
            Load Sample UK Statements
          </ui5-button>
        </div>
      </form>

      {% if data.LastImport != nil %}
      <div style="margin-top: 1rem;">
        <ui5-title level="H5">Last Import Summary: {%s data.LastImport.Filename %}</ui5-title>
        <ul>
          <li>Detected format: <strong>{%s strings.ToUpper(string(data.LastImport.Format)) %}</strong> ({%s data.LastImport.AccountName %})</li>
          <li>Rows parsed: <strong>{%d data.LastImport.TotalRows %}</strong></li>
          <li>Newly imported: <strong>{%d data.LastImport.Imported %}</strong></li>
          <li>Duplicates skipped: <strong>{%d data.LastImport.SkippedDupes %}</strong></li>
          <li>Auto-categorized by rules: <strong>{%d data.LastImport.AutoCategorized %}</strong></li>
          <li>Auto-flagged as transfers: <strong>{%d data.LastImport.AutoTransfers %}</strong></li>
        </ul>
      </div>
      {% endif %}
    </div>
  </ui5-card>

  <ui5-card>
    <ui5-card-header slot="header"
      title-text="Connected Accounts"
      subtitle-text="Accounts automatically discovered from imported CSV files">
    </ui5-card-header>
    <div class="fin-card-body">
      {% if len(data.Accounts) == 0 %}
      <div class="fin-empty">No accounts imported yet.</div>
      {% else %}
      <ui5-table id="tbl-accounts-{%dl data.RenderSeq %}" overflow-mode="Scroll">
        <ui5-table-header-row slot="headerRow">
          <ui5-table-header-cell><span>Account Name</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Institution</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Reference</span></ui5-table-header-cell>
          <ui5-table-header-cell><span>Currency</span></ui5-table-header-cell>
        </ui5-table-header-row>
        {% for _, acct := range data.Accounts %}
        <ui5-table-row>
          <ui5-table-cell><strong>{%s acct.Name %}</strong></ui5-table-cell>
          <ui5-table-cell>{%s strings.ToUpper(acct.Institution) %}</ui5-table-cell>
          <ui5-table-cell><code>{%s acct.AccountRef %}</code></ui5-table-cell>
          <ui5-table-cell>{%s acct.Currency %}</ui5-table-cell>
        </ui5-table-row>
        {% endfor %}
      </ui5-table>
      {% endif %}
    </div>
  </ui5-card>
</div>
```

---

[← Chapter 5: Web Server, Datastar & Brotli](05-Web-Server-and-Datastar.md) | [Contents](../README.md) | [Next: Application Entry Point & Test Suite →](07-Application-Entry-and-Tests.md)
