# Browser tests

Playwright tests for `html/terminal.css` and `html/browser/terminal.js`. Run them
from `vt/`:

```sh
npm ci
npm run test:browser:install
npm run test:browser
```

If your host cannot run one of the browsers, use the container:

```sh
npm run test:browser:docker
```

`test:browser:functional` runs on Chromium, Firefox and WebKit.
`test:browser:performance` runs on Chromium only. Reports go to `test-results/`.
