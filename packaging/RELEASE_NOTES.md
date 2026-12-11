Standalone builds of vid2text: no Python or other runtime needed.

**Download** the bundle for your system, unpack it, and read `QUICKSTART.txt`:

| System | File |
|---|---|
| Windows (most PCs) | `vid2text-…-windows-amd64.zip` |
| Windows on ARM | `vid2text-…-windows-arm64.zip` |
| Mac with Apple chip (M1 and later) | `vid2text-…-darwin-arm64.tar.gz` |
| Mac with Intel chip | `vid2text-…-darwin-amd64.tar.gz` |
| Linux (x86-64) | `vid2text-…-linux-amd64.tar.gz` |
| Linux (ARM64) | `vid2text-…-linux-arm64.tar.gz` |

You also need **ffmpeg** and **Tesseract** (installed normally, or copied
into the bundle's `tools` folder). Run `vid2text doctor` to check, and
`vid2text models` once for the higher-accuracy English model.

Windows users can drag a video onto `drop-video-here.bat`. On a Mac, the
first time, right-click `vid2text` and choose Open (the program is not
notarised by Apple).

`SHA256SUMS.txt` lists checksums for verifying downloads.
