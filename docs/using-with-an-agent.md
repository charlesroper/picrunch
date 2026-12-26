# Using picrunch with a coding agent

After you [install the `picrunch` skill](../README.md#use-with-a-coding-agent), ask your coding agent in plain English to shrink images or create modern web formats (`WebP` and `AVIF`). Your original files stay untouched unless you ask the agent to overwrite them, and the agent asks before it downloads `picrunch` or any image encoder.

## Example prompts

Copy or adapt a prompt below to match your folder and goal:

- **Optimise a folder for a website** (keeps originals untouched and saves results to `./optimised/`):

  > Optimise the images in `assets/` and create WebP and AVIF versions.

- **Keep every image within a file-size ceiling** (useful when a website or upload form sets a file-size ceiling; lowers quality automatically to fit and warns you if a file still cannot reach it):

  > Compress the hero images in `photos/` so each output fits within 150KB.

- **Shrink wide photos without stretching smaller ones** (caps width and keeps aspect ratio):

  > Optimise `photos/` and resize any image wider than 1600 pixels, leaving smaller images at their original size.

- **Compress with zero quality loss** (keeps exact pixels; creates smaller files where possible without lossy compression):

  > Run lossless compression on `archive/` so there is no quality loss.

- **Hold visual quality above a floor** (automatically picks the smallest JPEG, WebP and AVIF files that stay visually close to the original):

  > Optimise `photos/` using perceptual mode so visual quality stays high.

- **Convert animated GIFs to smaller video files** (creates MP4 and WebM files for `<video>` tags, skipping transparent or single-frame GIFs):

  > Optimise the animated GIFs in `demos/` and create MP4 and WebM video versions.

- **Preview what picrunch will touch before writing files:**

  > Do a dry run of picrunch on `assets/` and show me what it plans to process.

> [!WARNING]
> Back up your originals before you ask the agent to overwrite files in place. When a smaller same-format image is created, it replaces the original file.

- **Overwrite originals in place:**

  > Optimise `assets/` in place so smaller files replace the originals directly.

## Check or install image tools

You can also ask your agent to manage picrunch's encoders for you:

- **See which image tools are ready:**

  > Check which image encoders picrunch has installed.

- **Install available encoders** (the agent will ask for your confirmation before downloading anything):

  > Install the missing image encoders for picrunch.

- **Update or remove encoders installed by picrunch:**

  > Update picrunch's installed encoders.

  > Remove the encoders that picrunch installed.

## What to expect

- **Originals stay safe by default:** outputs land in `./optimised/` with your folder layout preserved unless you explicitly ask for in-place changes.
- **No silent downloads or admin prompts:** the agent asks before it downloads `picrunch` or any encoder tool, and never runs `sudo` or a system package manager. If an optional tool needs a manual install, the agent gives you the command to run yourself.
- **No larger outputs:** picrunch skips any result that is not smaller than your source file, and skips an AVIF copy unless it beats the WebP copy from the same image.
- **Fast file-size checks:** your agent reads picrunch's summary report to show total savings and file paths without opening your images.

For direct command-line flags, manual installation and the full list of 19 encoders, read the [picrunch README](../README.md).
