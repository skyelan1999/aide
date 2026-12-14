---
name: aide-image-generation
description: Create a raster image through Aide's native image-generation path when the user requests an image or an edit supported by the configured provider.
---

# Aide Image Generation

Aide has a native text-to-image provider path. The current path supports text prompts; do not promise reference-image editing or a specific model/account entitlement without checking the active configuration.

1. Identify the subject, intended use, aspect ratio, visual style, required details, and whether the image needs a transparent background.
2. For an existing raster image, use Aide's image-editing flow only when the active provider explicitly supports the requested edit. Otherwise explain the limitation and offer a text-only alternative.
3. Send the user-approved prompt through Aide's native image-generation flow. Do not send unrelated attachments or private workspace content.
4. Confirm Aide returned an actual image asset before saying generation is complete. Say it was saved to the workspace only when Aide provides a saved workspace path or attachment. Describe only visible details when reviewing it.
5. Prefer existing SVG, CSS, or other native assets for simple interface icons and diagrams; raster generation is not a substitute for editable vector artwork.

Do not invoke a paid provider, change model/provider settings, or transmit user material unless the user's request authorizes image generation. Respect the active approval and credential controls.
