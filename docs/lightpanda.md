# Read public pages with Lightpanda

Lightpanda is a small browser without a window. It may replace Brave for reading a page, and only on these terms:

- **Set `export LIGHTPANDA_DISABLE_TELEMETRY=true` before its session starts**, so it is inherited by whatever launches the browser.
- Use 1.0.11 or later (`lightpanda version`).
- Trusted public sites only: no sign-ins, no cookies, no private data, and never a kept profile.
- Reading only. Do not fill forms with it or use it to check what a person sees: it can report a hidden field as visible.
- When a page reads wrong or a read fails, use [Brave](browser.md).

With the variable set, `lightpanda fetch --fail-on-http-error --dump markdown <url>` prints a page; `--dump-selector <css>` reads one element and `--dump-max-bytes 4000` caps a long one. To drive it instead, start a session named for your task with `agent-browser --session <key> --engine lightpanda open <url>`, then `get text <selector>`, and `close` it when done. Neither needs an `fm-brave-profile` tab.

Install it once per Mac, no administrator needed: download `lightpanda-aarch64-macos` from the [1.0.11 release](https://github.com/lightpanda-io/browser/releases/tag/1.0.11), check that `shasum -a 256` prints `0abcfce928daa82d7ff7235351abc5b3f4fe906f5ce7a87d3765cced1e01ca53`, and put it at `~/.local/bin/lightpanda` with mode 755.
