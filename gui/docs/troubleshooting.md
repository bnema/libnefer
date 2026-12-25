# Troubleshooting

## Startup

| Symptom | Fix |
|---|---|
| `no Vulkan physical devices` | Install the Vulkan driver of your GPU. |
| `no Vulkan DRM device matches`, `matching Vulkan device missing` | Install or update the driver of the compositor's GPU. Rendering on another GPU is not supported. |
| `no one-plane exportable B8G8R8A8 modifier` | The driver and the compositor share no buffer layout. Update both. |
| `no usable fonts` | Install TrueType or OpenType fonts. |
| `validation layer ... unavailable` | Install the Vulkan validation layer, or unset `GUI_VULKAN_VALIDATION`. |
| Vulkan fails to start | A broken implicit layer may be the cause. Set `VK_LOADER_LAYERS_DISABLE=<layer>`. |
| A Wayland global is missing | Use a compositor with linux-dmabuf and linux-drm-syncobj. |
| The first frame is slow | Name an installed font whose file name starts with the family name, such as `NotoSans-Regular.ttf`. |

## On screen

| Symptom | Fix |
|---|---|
| Black window, or text is invisible | Set `background` and `color` on the root. |
| `host` window never appears | Check the error of `Draw` or `Err`. |
| Window stops updating | Call `Released` for each readable `ReleaseFD`. |
| Window stops updating and `Released` is called | The layout may fail: `Measure` returns the error. See [layout limits](layout.md#limits). |
| Changes from another goroutine do not show | Send them over a channel your loop selects on, then call `Invalidate`. |
| Tooltips or animations do not run | Arm a timer for [`Deadline`](runtime.md#when-to-render-again). |
| State jumps to another widget | Give each widget a unique `Key`. |
| A percentage height is zero | Set `height` on the parents, from the root down. |
| A `Scroll` does not scroll | [Bound its height](layout.md#scrolling). |
| Paste does nothing | Set `RendererConfig.Clipboard`; with `host`, use `host.NewClipboard`. |

## Debug build

Build with `-tags gui_debug` and read `Frame.Diagnostics` for duplicate keys, ignored options and lists that build too many rows. Using a `Node` from an earlier frame panics.
