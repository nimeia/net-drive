# Prototype Instructions

Run the local server yourself and open the preview in the browser available to this environment. Do not give the user server-start instructions when you can run it.

Before making substantial visual changes, use the Product Design plugin's `get-context` skill when the visual source is unclear or no longer matches the current goal. When the user gives durable prototype-specific design feedback, preferences, or decisions, record them in `AGENTS.md`.

When implementing from a selected generated mock, treat that image as the source of truth for layout, component anatomy, density, spacing, color, typography, visible content, and hierarchy.

## Selected visual direction

The 2026-11-30 reconstruction supersedes `design/developer-mount-selected.png` as the layout source. Keep that image as history.

- Build a Windows desktop control center in Simplified Chinese.
- Ink canvas with a cool radial wash, lifted cards, hairline borders, and one frost accent for actions and the drive letter. Emerald, amber, and red appear only beside an icon and a word.
- Use a 68px icon-only left navigation rail. The active item is a soft tile. Avoid a wide labeled sidebar.
- Use a 46px frameless title bar: wordmark, icon-plus-text mount health, and window controls. The title bar is the drag region.
- On the workspace, the drive letter is the typographic subject. Pair it with one connection-path card, four metric tiles, and a short activity list. Do not add a second page title that competes with the drive letter.
- Extend the same surfaces across workspace, add/connect flow, activity, diagnostics, settings, and error/recovery states.
- Keep the main flow focused on connecting, validating, mounting, opening in Explorer, reconnecting, and safely unmounting.
- Keep status communication explicit with icon plus text; never depend on color alone.

Build app UI in `src/`. Keep `.openai/hosting.json`, `worker/index.js`, `scripts/prepare-sites-build.mjs`, and `tests/sites-worker.test.mjs` intact so the same local prototype can be handed to Sites. Before a Sites handoff, run `npm run build` and `npm run test:sites`; the build must leave `dist/client/index.html`, `dist/server/index.js`, and `dist/.openai/hosting.json`.
