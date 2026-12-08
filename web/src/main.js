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
