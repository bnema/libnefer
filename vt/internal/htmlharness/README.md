# HTML browser harness

This development-only Playwright harness verifies the embedded HTML frontend. It
loads `html/terminal.css` and `html/browser/terminal.js` directly; no production
server or transport is involved.

## Locked environment

`package-lock.json` pins Playwright 1.62.1 and these browser builds:

| Engine | Browser version | Playwright revision |
|---|---:|---:|
| Chromium | 151.0.7922.34 | 1234 |
| Firefox | 153.0 | 1538 |
| WebKit | 26.5 | 2336 |

Run locally when the host supports all browser builds:

```sh
npm ci
npm run test:browser:install
npm run test:browser
```

Use the matching official container on unsupported Linux distributions:

```sh
npm run test:browser:docker
```

CI installs the same locked browsers and runs the full matrix on Ubuntu.

## Evidence

The three-engine container matrix passes typed snapshot and row application,
hostile-text safety, complete validation before mutation, IME composition,
non-text keys, synchronous default-prevention decisions, pointer, wheel, resize,
focus, typed themes, lifecycle cleanup, and a self-only `script-src`/`style-src`
CSP. The CSP fixture uses external static assets and reports no policy violation.

The Chromium performance gate compares the terminal with the same cells drawn as
bare elements, on the same page and at the same moment. It uses medians and
ratios, so the load of the machine does not decide the result:

| Workload | Compared with | Usual ratio | Gate |
|---|---|---:|---:|
| 120×40 snapshot | bare elements | 1.4 to 2.5 | < 4 |
| 240×80 snapshot | bare elements | 1.8 to 2.8 | < 4 |
| One 120-column row | a 120×40 snapshot | 0.03 to 0.07 | < 0.25 |

The final frame must hold exactly 19,200 cells in 80 rows. The times behind the
ratios are in the JSON report. The gate finds large slowdowns; the functional
tests check that text updates reuse the cells.

The functional matrix and serial Chromium performance run write separate JSON
reports under `test-results/`. They are local/CI artifacts rather than committed
files.

## Accessibility scope

Automated checks cover a named group, a labeled keyboard-focusable text input,
visible focus styling, synchronized plain-text output, and reduced-motion CSS.
The visual grid is `aria-hidden` to avoid exposing thousands of fragmented cell
nodes; assistive technology receives the bounded plain-text representation.
`role="application"` is not used, browser zoom remains available, and browser or
system shortcuts are not prevented unless the synchronous consumer decision
requests it.

No claim of full screen-reader equivalence is made. A product consumer should
run its own assistive-technology acceptance pass with the surrounding labels,
shortcut policy, announcements, and session behavior before presenting the
frontend as a complete terminal replacement.

## Inherited output limits

The current core model drops combining marks and does not coalesce ZWJ
sequences. The harness verifies composed browser input but does not claim that
the renderer can recover combining or ZWJ output absent from `core.Frame`.
