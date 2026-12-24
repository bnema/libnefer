import { test, expect } from '@playwright/test';
import path from 'node:path';

const root = process.cwd();

/** @param {number} width @param {number} height @param {string} text */
function snapshot(width, height, text) {
  const cells = Array.from({ length: width }, (_, column) => ({ column, width: 1, text, style: 0 }));
  return {
    schemaVersion: 2,
    width,
    height,
    snapshot: true,
    styles: [{ foreground: { kind: 0 }, background: { kind: 0 }, underlineColor: { kind: 0 } }],
    rows: Array.from({ length: height }, (_, row) => ({ row, cells })),
    cursor: { row: 0, column: 0, visible: false, style: 0, styleSet: false }
  };
}

test('keeps sustained snapshot and row replacement work bounded', async ({ page, browserName }, testInfo) => {
  test.skip(browserName !== 'chromium', 'reference performance budget uses pinned Chromium');
  await page.setContent('<div id="terminal"></div>');
  await page.addStyleTag({ path: path.join(root, 'html/terminal.css') });
  await page.addScriptTag({ path: path.join(root, 'html/browser/terminal.js') });

  const metrics = await page.evaluate(async ({ first, second, large, otherLarge }) => {
    const terminal = VevTerminal.mount(document.querySelector('#terminal'), { label: 'Performance terminal' });
    const plain = document.createElement('div');
    document.body.append(plain);
    const layout = () => document.body.getBoundingClientRect();
    const timed = (work) => {
      const start = performance.now();
      work();
      layout();
      return performance.now() - start;
    };
    // The same cells as bare elements: what this browser needs at the least, on
    // this machine and under its load of the moment.
    const drawPlain = (frame) => plain.replaceChildren(...frame.rows.map((row) => {
      const line = document.createElement('div');
      line.append(...row.cells.map((cell) => {
        const element = document.createElement('span');
        element.textContent = cell.text;
        return element;
      }));
      return line;
    }));
    const median = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];
    // Each apply is timed next to its reference, so that both meet the same load.
    const compare = async (frames, count) => {
      const applied = [];
      const reference = [];
      for (let index = 0; index < count; index += 1) {
        const frame = frames[index % 2];
        reference.push(timed(() => drawPlain(frame)));
        plain.replaceChildren();
        layout();
        applied.push(timed(() => terminal.apply(frame)));
        await new Promise(requestAnimationFrame);
      }
      return { applied: median(applied), reference: median(reference) };
    };

    terminal.apply(first);
    layout();
    const snapshots = await compare([second, first], 21);
    const rows = [];
    for (let index = 0; index < 50; index += 1) {
      // Alternate both rows so every timed apply performs a real replacement
      // instead of re-applying the same row through the no-op reuse path.
      const rowUpdate = {
        ...(index % 2 === 0 ? first : second),
        snapshot: false,
        rows: [(index % 2 === 0 ? second : first).rows[20]]
      };
      rows.push(timed(() => terminal.apply(rowUpdate)));
      await new Promise(requestAnimationFrame);
    }
    const largeSnapshots = await compare([large, otherLarge], 9);
    return {
      snapshots,
      row: median(rows),
      largeSnapshots,
      snapshotRatio: snapshots.applied / snapshots.reference,
      rowRatio: median(rows) / snapshots.applied,
      largeRatio: largeSnapshots.applied / largeSnapshots.reference,
      cells: document.querySelectorAll('.vev-terminal__cell').length,
      rows: document.querySelectorAll('.vev-terminal__row').length
    };
  }, {
    first: snapshot(120, 40, 'A'),
    second: snapshot(120, 40, 'B'),
    large: snapshot(240, 80, 'C'),
    otherLarge: snapshot(240, 80, 'D')
  });

  testInfo.annotations.push({ type: 'performance', description: JSON.stringify(metrics) });
  // Ratios, not milliseconds: a budget in time measures the load of the machine.
  expect(metrics.snapshotRatio).toBeLessThan(4);
  expect(metrics.rowRatio).toBeLessThan(0.25);
  expect(metrics.largeRatio).toBeLessThan(4);
  expect(metrics.cells).toBe(240 * 80);
  expect(metrics.rows).toBe(80);
});
