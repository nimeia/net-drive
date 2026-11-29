# Developer Mount desktop redesign QA

## Comparison target

- Source visual truth: `C:\dev\net-drive\desktop-ui\design\developer-mount-selected.png`
- Final browser-rendered implementation: `C:\dev\net-drive\desktop-ui\design\prototype-workspace-final.png`
- Final full-view comparison: `C:\dev\net-drive\desktop-ui\design\qa-workspace-pass3.png`
- Final focused hero comparison: `C:\dev\net-drive\desktop-ui\design\qa-workspace-focus-final.png`
- Additional states:
  - `C:\dev\net-drive\desktop-ui\design\prototype-error-state.png`
  - `C:\dev\net-drive\desktop-ui\design\prototype-unmounted-state.png`
  - `C:\dev\net-drive\desktop-ui\design\prototype-workspace-960.png`
- Route/state: workspace overview, dark theme, mounted and authenticated
- Local preview: `http://127.0.0.1:4280/`

## Viewport and normalization

- Source pixels: 1487 × 1058.
- Implementation screenshot pixels: 1280 × 720.
- Implementation CSS viewport: 1280 × 720.
- Browser-reported device pixel ratio at the standard viewport: 2. The browser capture API returned a CSS-normalized 1280 × 720 image.
- The source was normalized to the same 16:9 viewport by cropping its top 1487 × 836 content region and resizing that crop to 1280 × 720. This keeps title bar, navigation, hero, connection path, and status strip aligned without comparing browser chrome or a mismatched tall frame.
- A separate 960 × 720, DPR 1 capture verified the minimum supported window. DOM measurements reported no horizontal overflow: document width 960, shell width 960, main client/scroll width 882/882.

## Full-view comparison evidence

The final side-by-side comparison shows the intended softened dark Windows aesthetic, the same information hierarchy, the same left-to-right local/security/remote path, restrained blue-gray surfaces, cyan action color, green healthy states, and a compact icon-only rail. The implementation intentionally narrows the source rail to 68 px and adds a small workspace toolbar with an “添加工作区” action; both changes directly address the selected redesign brief and add required product functionality.

The source uses a TLS example. The implementation displays “认证通道” in the captured non-TLS preview because the existing local server configuration is authenticated but not TLS-enabled. When TLS is enabled in the connection form, the same components switch to TLS-specific copy and state.

## Focused comparison evidence

The focused hero comparison confirms:

- Segoe UI / Microsoft YaHei UI fallbacks preserve the source’s clean Windows typography and Chinese/Latin hierarchy.
- The final title weight is softer than the first implementation and no longer feels blocky.
- Primary action size, corner radius, blue tone, icon treatment, and spacing match the confidence-oriented source.
- Phosphor icons provide one consistent outlined icon family; no emoji, custom inline SVG, placeholder illustration, or CSS-drawn icon substitutes are used.
- Connection-node cards, link dots, labels, and semantic colors retain the source composition while supporting authenticated and TLS variants.

## Required fidelity surfaces

- Fonts and typography: passed. Title weight, display scale, body hierarchy, line height, letter spacing, mixed Chinese/Latin optical balance, and button labels are coherent at 1280 and 960 widths.
- Spacing and layout rhythm: passed. The 68 px rail, 72 px title bar, page padding, hero grid, node spacing, status strip, dialog spacing, and vertical scroll behavior are stable. The toolbar is an intentional functional addition.
- Colors and visual tokens: passed. Background/surface hierarchy, border opacity, cyan focus/action color, green success, amber pending, and red error tokens are consistent across pages and states. Contrast and focus outlines remain visible.
- Image quality and asset fidelity: passed. The target contains interface icons rather than photographic or illustrative assets. The implementation uses a production icon library at native vector quality and does not introduce raster artifacts.
- Copy and content: passed. Mounted, unmounted, connecting, reconnecting, TLS/authenticated, and error copy are explicit and standalone. Tokens are described accurately as excluded from logs rather than falsely claiming credential-manager persistence.
- Accessibility: passed. Navigation and icon controls have accessible names, forms have labels, toggles expose switch state, dialogs expose modal semantics, status/error regions are announced, keyboard focus is visible, and reduced-motion rules are present.
- Viewport resilience: passed for the supported Windows desktop range. The minimum 960 × 720 viewport has no horizontal overflow and uses a vertically scrollable stacked hero.

## Interaction and runtime evidence

- Tested navigation: workspace, activity, diagnostics, and settings.
- Tested four-step workspace flow: connection form, async environment checks, mount options, and completion.
- Tested primary states: mount, safe unmount, reconnect/retry, simulated failure, corrected error-state semantics, and return to mounted state.
- Tested responsive desktop viewport: 960 × 720.
- Browser console errors after the final mounted state: none.
- Native runtime evidence: `DeveloperMount.exe` launched a responsive frameless WebView2 window with the expected title.
- Real filesystem evidence: WinFsp mounted Z:, enumerated the repository, read `README.md`, and removed the drive after the mount process exited.

## Comparison history

### Pass 1 — blocked

- [P2] Hero hierarchy and primary action were too dense and visually small relative to the source.
  - Fix: increased horizontal page rhythm, reduced hero minimum height, normalized display scale, enlarged the hero action, and balanced connection/status typography.
- [P2] The compact rail tooltip remained visible after pointer navigation in the captured state.
  - Fix: limited tooltips to hover while preserving focus outlines and accessible names.
- Post-fix evidence: `C:\dev\net-drive\desktop-ui\design\qa-workspace-pass2.png`.

### Pass 2 — blocked

- [P2] The Chinese hero title still resolved to a heavier optical weight than the softened source.
  - Fix: lowered the hero-eyebrow weight so Microsoft YaHei/Segoe fallbacks render as a calmer regular/medium face.
- Post-fix evidence: `C:\dev\net-drive\desktop-ui\design\qa-workspace-pass3.png` and `C:\dev\net-drive\desktop-ui\design\qa-workspace-focus-final.png`.

### State QA — blocked, then fixed

- [P2] Switching from diagnostics to the failure preview retained the previous scroll position and initially cropped the top of the workspace.
  - Fix: reset the main content scroll position whenever the active view changes.
- [P2] Error and unmounted states reused healthy subtitle/status colors or latency copy.
  - Fix: added error-specific subtitle color and explicit unmounted status-strip copy.
- Post-fix evidence: `prototype-error-state.png` and `prototype-unmounted-state.png`.

### Pass 3 — passed

No actionable P0, P1, or P2 visual, semantic, responsive, interaction, or accessibility findings remain. The remaining differences are intentional product additions or runtime-dependent security copy.

## Follow-up polish

- [P3] A signed application icon and installer artwork would improve Windows shell presentation when release branding is available.
- [P3] A future tray implementation could support “close to tray”; the current UI avoids presenting that unsupported behavior.

final result: passed
