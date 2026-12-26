# beUI components

Copied from the [beUI](https://beui.dev/) registry (`https://beui.dev/r/<name>.json`) on 2026-12-26 under the MIT license in [LICENSE](LICENSE). This code is now maintained here.

- `animated-sidebar`: submenus are removed.
- `animated-sidebar`: `onSelect` receives the click event, so that a link can go through the router.
- `animated-sidebar`: the mobile drawer has a default width, because its portal cannot read the provider's CSS variables.
- `animated-badge`: content swaps use `mode="wait"`. The original `popLayout` mode injects `<style>` elements, which the console's content security policy blocks.
- `input`: unchanged.

Do not add components that inject styles or load remote resources.
