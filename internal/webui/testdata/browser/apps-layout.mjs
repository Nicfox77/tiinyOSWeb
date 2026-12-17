/* Pocket Console — installed app layout check.
 *
 * The installed app table used to be squeezed into five narrow columns on a
 * phone, which turned every value into a column of single letters. This
 * script loads the apps page in a real browser at a range of phone and
 * desktop widths and checks that:
 *
 *   1. the page never scrolls sideways;
 *   2. the app name and the service identifier are readable lines and are
 *      never broken into one or two characters per line;
 *   3. the phone layout shows the status and the ports, CPU and memory as
 *      label and value rows;
 *   4. a wide screen still shows the accessible five column table.
 *
 * It is a development tool, not part of the Go test suite: it needs a
 * browser and a running console.
 *
 * Usage:
 *   npm install playwright-core
 *   POCKET_CONSOLE_URL=http://127.0.0.1:8431 \
 *   PLAYWRIGHT_CHROMIUM_PATH=/path/to/chrome \
 *     node internal/webui/testdata/browser/apps-layout.mjs
 *
 * Environment:
 *   POCKET_CONSOLE_URL       console to check, default http://127.0.0.1:8431
 *   PLAYWRIGHT_CHROMIUM_PATH chromium or chrome executable to drive
 *   POCKET_CONSOLE_SHOTS     directory for the screenshots, default /tmp
 */

import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);

const BASE_URL = process.env.POCKET_CONSOLE_URL || "http://127.0.0.1:8431";
const SHOT_DIR = process.env.POCKET_CONSOLE_SHOTS || "/tmp/pocket-console-shots";
const EXECUTABLE = process.env.PLAYWRIGHT_CHROMIUM_PATH || "";

const PHONE_WIDTHS = [320, 375, 390, 412];
const DESKTOP_WIDTHS = [768, 1280];
const THEMES = ["light", "dark"];

/* A word that is one or two characters wide is the squeeze this check looks
   for. Six characters is a comfortable minimum for a readable line. */
const MIN_LINE_WIDTH = 40;
const MIN_CHARS_PER_LINE = 6;

let chromium;
try {
  ({ chromium } = require("playwright-core"));
} catch (error) {
  console.error("playwright-core is not installed: npm install playwright-core");
  process.exit(2);
}

const failures = [];
const results = [];

function fail(scope, message) {
  failures.push(`${scope}: ${message}`);
}

/* accessibilityTree returns the roles the browser exposes for the installed
   app table. The narrow screen layout changes the display of the table, so
   the check looks at the accessibility tree: the table structure has to
   survive the change, and every measurement has to carry its label. */
async function accessibilityTree(page) {
  const client = await page.context().newCDPSession(page);
  await client.send("Accessibility.enable");
  const { nodes } = await client.send("Accessibility.getFullAXTree");
  await client.detach();
  return nodes
    .filter((node) => !node.ignored)
    .map((node) => ({ role: node.role?.value ?? "", name: node.name?.value ?? "" }));
}

async function checkPage(page, width, theme) {
  const scope = `${width}px/${theme}`;
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme });
  await page.goto(`${BASE_URL}/apps`, { waitUntil: "load" });

  const report = await page.evaluate(
    ({ minLineWidth, minCharsPerLine }) => {
      const measure = (element) => {
        const node = element.firstChild;
        if (!node || node.nodeType !== 3) {
          return { lines: 1, minWidth: element.getBoundingClientRect().width, text: element.textContent.trim() };
        }
        const range = document.createRange();
        range.selectNodeContents(element);
        const rects = Array.from(range.getClientRects()).filter((r) => r.width > 0 && r.height > 0);
        const minWidth = rects.length ? Math.min(...rects.map((r) => r.width)) : 0;
        return { lines: rects.length, minWidth, text: element.textContent.trim() };
      };
      const visible = (element) => {
        if (!element) return false;
        const rect = element.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0;
      };
      const root = document.documentElement;
      const wrap = document.querySelector(".apps-wrap");
      const table = document.querySelector("main .table");
      const rows = Array.from(document.querySelectorAll("main .table tbody tr"));
      const cards = rows.map((row) => {
        const name = row.querySelector(".cell-title .row-title") || row.querySelector(".cell-title");
        const id = row.querySelector(".cell-title .row-meta");
        const status = row.querySelector(".pill");
        const metrics = Array.from(row.querySelectorAll(".cell-metric")).map((cell) => {
          const label = cell.querySelector(".cell-label");
          const value = cell.querySelector(".cell-value");
          return {
            label: label ? label.textContent.trim() : "",
            labelVisible: visible(label),
            value: value ? value.textContent.trim() : "",
            valueVisible: visible(value),
          };
        });
        return {
          name: name ? name.textContent.trim() : "",
          nameVisible: visible(name),
          nameMeasure: name ? measure(name) : null,
          id: id ? id.textContent.trim() : "",
          idVisible: visible(id),
          idMeasure: id ? measure(id) : null,
          status: status ? status.textContent.trim() : "",
          statusVisible: visible(status),
          metrics,
        };
      });
      return {
        theme: document.documentElement.getAttribute("data-theme"),
        documentOverflow: root.scrollWidth - root.clientWidth,
        bodyOverflow: document.body.scrollWidth - root.clientWidth,
        wrapOverflow: wrap ? wrap.scrollWidth - wrap.clientWidth : 0,
        tableDisplay: table ? getComputedStyle(table).display : "",
        theadDisplay: table && table.querySelector("thead") ? getComputedStyle(table.querySelector("thead")).display : "",
        cardLayout: cards.length > 0 && getComputedStyle(rows[0]).display !== "table-row",
        cards,
        catalogue: Array.from(document.querySelectorAll(".catalogue-row")).map((row) => {
          const title = row.querySelector(".row-title");
          const meta = row.querySelector(".row-meta");
          return {
            title: title ? title.textContent.trim() : "",
            titleMeasure: title ? measure(title) : null,
            meta: meta ? meta.textContent.trim() : "",
            metaMeasure: meta ? measure(meta) : null,
          };
        }),
      };
    },
    { minLineWidth: MIN_LINE_WIDTH, minCharsPerLine: MIN_CHARS_PER_LINE },
  );

  results.push({ scope, ...report });

  if (report.documentOverflow > 1) {
    fail(scope, `the page scrolls sideways by ${report.documentOverflow}px`);
  }
  if (report.bodyOverflow > 1) {
    fail(scope, `the body scrolls sideways by ${report.bodyOverflow}px`);
  }
  if (report.wrapOverflow > 1) {
    fail(scope, `the app list scrolls sideways by ${report.wrapOverflow}px`);
  }
  if (report.theme !== theme) {
    fail(scope, `the page renders the ${report.theme} theme, want ${theme}`);
  }

  const phone = width <= 680;

  /* The catalogue rows are part of the apps page too, so they have to stay
     readable at every width. */
  for (const row of report.catalogue) {
    for (const [kind, text, measured] of [
      ["catalogue name", row.title, row.titleMeasure],
      ["catalogue description", row.meta, row.metaMeasure],
    ]) {
      if (!measured || !text) {
        continue;
      }
      if (measured.lines > 1 && measured.minWidth < MIN_LINE_WIDTH) {
        fail(scope, `the ${kind} "${text}" is squeezed to ${Math.round(measured.minWidth)}px wide`);
      }
      if (measured.lines > Math.ceil(text.length / MIN_CHARS_PER_LINE)) {
        fail(scope, `the ${kind} "${text}" is broken over ${measured.lines} lines`);
      }
    }
  }

  for (const card of report.cards) {
    if (!card.nameVisible || card.name === "") {
      fail(scope, `the app name "${card.name}" is not visible`);
    }
    /* A name that fits on one line is as narrow as the name itself. The
       squeeze only shows when a name is broken over several lines and every
       one of them is a few characters wide. */
    if (card.nameMeasure && card.nameMeasure.lines > 1 && card.nameMeasure.minWidth < MIN_LINE_WIDTH) {
      fail(scope, `the app name "${card.name}" is squeezed to ${Math.round(card.nameMeasure.minWidth)}px wide`);
    }
    if (card.nameMeasure && card.nameMeasure.lines > Math.ceil(card.name.length / MIN_CHARS_PER_LINE)) {
      fail(scope, `the app name "${card.name}" is broken over ${card.nameMeasure.lines} lines`);
    }
    if (!card.idVisible || card.id === "") {
      fail(scope, `the service id of "${card.name}" is not visible`);
    }
    if (card.idMeasure && card.idMeasure.lines > 1 && card.idMeasure.minWidth < MIN_LINE_WIDTH) {
      fail(scope, `the service id "${card.id}" is squeezed to ${Math.round(card.idMeasure.minWidth)}px wide`);
    }
    if (!card.statusVisible || card.status === "") {
      fail(scope, `the status of "${card.name}" is not visible`);
    }
    for (const metric of card.metrics) {
      if (!metric.valueVisible || metric.value === "") {
        fail(scope, `the ${metric.label} value of "${card.name}" is not visible`);
      }
      /* The per cell label belongs to the phone layout. On a wide screen the
         column heading already names the value. */
      if (phone && !metric.labelVisible) {
        fail(scope, `the ${metric.label} label of "${card.name}" is not visible`);
      }
    }
  }

  if (phone) {
    if (!report.cardLayout) {
      fail(scope, "the app rows are still a table row instead of a card");
    }
    if (report.theadDisplay !== "none") {
      fail(scope, "the column headings are still shown on a phone");
    }
    for (const card of report.cards) {
      const labels = card.metrics.map((m) => m.label);
      if (labels.join(",") !== "Ports,CPU,Memory") {
        fail(scope, `the measurements of "${card.name}" are ${labels.join(",")}, want Ports,CPU,Memory`);
      }
    }
  } else {
    if (report.tableDisplay !== "table") {
      fail(scope, `the wide screen layout is ${report.tableDisplay}, want table`);
    }
    if (report.theadDisplay === "none") {
      fail(scope, "the column headings are missing on a wide screen");
    }
    for (const card of report.cards) {
      for (const metric of card.metrics) {
        if (metric.labelVisible) {
          fail(scope, `the ${metric.label} label is shown twice on a wide screen`);
        }
      }
    }
  }

  await page.screenshot({
    path: `${SHOT_DIR}/apps-${width}-${theme}.png`,
    fullPage: true,
  });

  /* The table structure has to survive the change of display: a screen
     reader still meets a table with a row heading per app and a named cell
     per measurement. */
  const tree = await accessibilityTree(page);
  const roles = tree.map((node) => node.role);
  for (const role of ["table", "rowgroup", "row", "rowheader", "cell"]) {
    if (!roles.includes(role)) {
      fail(scope, `the accessibility tree has no ${role}`);
    }
  }
  const table = tree.find((node) => node.role === "table");
  if (table && !/Installed applications/.test(table.name)) {
    fail(scope, `the table has no caption, found "${table.name}"`);
  }
  const cells = tree.filter((node) => node.role === "cell").map((node) => node.name);
  if (width <= 680) {
    /* On a phone the column headings are gone, so every measurement carries
       its own label. */
    for (const label of ["Ports", "CPU", "Memory"]) {
      if (!cells.some((name) => name.toLowerCase().startsWith(label.toLowerCase()))) {
        fail(scope, `no cell is named after the ${label} label`);
      }
    }
  }
}

const browser = await chromium.launch({
  executablePath: EXECUTABLE || undefined,
  args: ["--no-sandbox"],
});

await mkdir(SHOT_DIR, { recursive: true });
const context = await browser.newContext();
const page = await context.newPage();

for (const theme of THEMES) {
  for (const width of [...PHONE_WIDTHS, ...DESKTOP_WIDTHS]) {
    await checkPage(page, width, theme);
  }
}

/* The theme toggle must still flip the page between the two palettes. */
await page.setViewportSize({ width: 390, height: 900 });
await page.goto(`${BASE_URL}/apps`, { waitUntil: "load" });
const before = await page.evaluate(() => document.documentElement.getAttribute("data-theme"));
await page.click("#theme-toggle");
const after = await page.evaluate(() => document.documentElement.getAttribute("data-theme"));
if (before === after) {
  fail("theme toggle", `the toggle did not change the theme (${before})`);
}

await browser.close();

console.log(JSON.stringify({ base: BASE_URL, shots: SHOT_DIR, failures, results }, null, 2));
if (failures.length > 0) {
  console.error(`\n${failures.length} layout problems:`);
  for (const failure of failures) {
    console.error(` - ${failure}`);
  }
  process.exit(1);
}
console.log("\nlayout check passed");
