# vid2text

Turns a screen recording of someone scrolling through a document (a PDF
viewer, an e-reader, a web page of scanned pages) into:

* clean 300 dpi page images, sized to Letter or A4,
* a **searchable PDF** (page images + hidden text layer), optionally a small one,
* a **rebuilt PDF** where every line is typeset again in real fonts at the
  place and size it has on the original page,
* plain text, proofreading sheets and quality-check images.

`vid2text` is a single executable written in Go. It needs **no Python, no
runtime and no libraries**. It calls two external programs:

| program | used for | required |
|---|---|---|
| `ffmpeg` / `ffprobe` | decoding the video | yes (not needed if the input is a folder of frame images) |
| `tesseract` | text recognition | yes |
| `pdftoppm`, `pdfinfo` (poppler) | spot-check renders of the finished PDFs | optional |

Everything else (motion tracking, super-resolution, cleanup, PDF writing,
font embedding, proof sheets, overlays) is built in. The PDF writer, image
filters and text renderer are part of the program; the fonts are embedded.

## Install

1. Download the bundle for your system from the
   [Releases page](https://github.com/demonztarz/vid-to-text/releases) and
   unpack it (or build it yourself, see *Building*). Each bundle holds the
   program, `QUICKSTART.txt`, and empty `tools` and `models` folders.
2. Make `ffmpeg`, `ffprobe` and `tesseract` available, either:
   * installed normally on `PATH` (Linux: `apt install ffmpeg tesseract-ocr`;
     macOS: `brew install ffmpeg tesseract`; Windows: the ffmpeg "essentials"
     build and the UB-Mannheim Tesseract installer), **or**
   * copied into a `tools` folder next to `vid2text` (it also looks in
     `tools/bin`, `tools/ffmpeg/bin` and `tools/tesseract`), so the whole thing
     can be carried around as one folder, **or**
   * in a folder named by the `VID2TEXT_TOOLS` environment variable.
3. Check it: `vid2text doctor`
4. Optional, for better recognition: `vid2text models` downloads Tesseract's
   higher-accuracy English model (`tessdata_best`) from GitHub. If direct
   downloads are blocked it falls back to a shallow `git clone`. Models are
   kept in `models/` next to the executable if that folder exists, else in
   `~/.vid2text/models` (or `VID2TEXT_MODELS`).

## Use

```
vid2text run recording.mp4 -small -best
```

This runs every stage into `runs/recording/` and prints progress. Long
videos take several minutes; to run in the background:

```
vid2text run recording.mp4 -background
vid2text status -run runs/recording
```

A run can be stopped and restarted: finished stages are skipped. Use
`-from <stage>` to redo a stage and everything after it, or run one stage:

```
vid2text clean -run runs/recording -paper a4
vid2text rebuild -run runs/recording
```

The input can also be a folder of numbered frame images (PNG/JPEG).

### Run folder

| folder | contents |
|---|---|
| `1-frames` | the usable frames, `track.json` (position of every frame on the strip, sharpness, blended frames, pages) |
| `2-pages` | each page combined from the frames: `page-N.png` (final, 2× resolution), `-stitch.png`, `-superres.png`, `pages.json` (method and scores) |
| `3-clean` | cropped, whitened, 300 dpi pages and their `.json` (crop, picture regions) |
| `4-ocr` | Tesseract `hOCR`, text and `page-N.json` with every line and word position |
| `5-corrections` | one correction file per page, and `proof/` proofreading sheets |
| `6-rebuilt` | rendered typeset pages, overlays against the original, `check.json` scores |
| `qa` | thumbnail sheets, close-up comparisons, `sharpness.csv`, PDF spot checks |
| `output` | `<name>.pdf` (searchable), `<name>-small.pdf`, `<name>-rebuilt.pdf`, text files |

## What each stage does

**1. Frames.** The scrolling area is found automatically by ignoring parts
of the picture that never change (toolbars, scrollbars); give `-roi x,y,w,h`
to set it. For each frame the scroll distance is measured against the last
sharp frame with a coarse-to-fine image match and refined to a fraction of
a pixel. Frames that are much softer than their neighbours (blended or
ghosted frames, which some recorders and players produce) are dropped. The
brightness of the long strip is used to split it into pages at the dark
gaps between them (`-page-height` cuts it when there are no gaps).

**2. Combine.** *Stitching:* every row of the page comes from the frame in
which that row was nearest the middle of the screen. *Super-resolution:*
every frame that shows the page is aligned to the stitched page with
Lucas–Kanade sub-pixel registration, and the frames are accumulated on a
grid twice as fine. For each strip of the page only the sharpest half of
the frames covering it are used. A page falls back to stitching when the
super-resolved version is softer or disagrees with the frames (moving
content, cover photos) — see `pages.json` and `qa/sharpness.csv`.

**3. Clean.** Finds the paper and crops off the gaps and edge shadows;
divides by an estimate of the background so the paper is evenly white,
leaving photographs and drawings untouched (they are detected as regions of
mid-tones with little bare paper); sets the darkest ink to black; scales to
300 dpi Letter or A4 (`-paper auto|letter|a4`); and darkens faint text lines
so they match the rest of the page (`-darken=false` turns this off).

**4. OCR and searchable PDF.** Tesseract recognises each page; the line and
word boxes and baselines are saved. The PDF has each page image with every
word placed invisibly over it, so text can be searched and selected.
`-small` also writes a compact version (1-bit for text-only pages, JPEG for
pages with pictures). `-best` uses the higher-accuracy model.

**5. Proofreading and corrections.** `5-corrections/proof/page-N-1.png` etc.
show the page with every line boxed, numbered and coloured by style, beside
the recognised text. Fix things by editing `5-corrections/page-N.txt`:

```
12: The right text            replace the text of line 12
12 style heading              body heading sidenote toc pagenum header footer caption
12 bold | 12 italic | 12 regular
12 delete                     drop line 12
12 image                      keep line 12 as a picture from the scan
12 split                      split line 12 at its widest word gap (two columns)
12 split 1240                 split at x = 1240 px; the parts become 12a and 12b
12 dropcap                    the first letter of line 12 is a decorative initial
add 300 1450 2200 1500 body: Missing text    add a line the recognition missed
picture 100 200 900 700       keep a region as a picture
nopicture 100 200 900 700     do not treat a region as a picture
```

Then `vid2text proof -run …` to see the result and `vid2text rebuild -run …`.
Correction files are never overwritten. Line numbers come from text
recognition, so if the `ocr` stage is redone (or an earlier stage with
`-from`), check the new proof sheets: the log warns about pages that have
corrections, and the previous recognition is kept as `4-ocr/page-N.prev.json`.

**6. Rebuild.** Each line is set at its recorded baseline, with the font size
measured from the scan and the horizontal scale matched to the original
word widths: body text, side notes, headings, contents pages (dot leaders
on a common grid, right-aligned page numbers), page numbers, running heads
and captions. Fonts are Liberation Serif (same letter widths as Times) and
Liberation Sans Bold for headings, embedded in the PDF. Photos and drawings
are kept as images; straight rules are redrawn as sharp vector lines.
Repeated headers and footers are made consistent across pages (odd and even
pages separately) and page numbers are fitted to the page sequence.
Every rebuilt page is laid over its original (`6-rebuilt/page-N-overlay.png`:
red = only in the original, blue = only in the rebuild, black = both) and
scored; pages that do not line up are listed in the log and `check.json`.

**QA.** `qa/thumbs-*.jpg` thumbnail sheets of every stage, `qa/closeup-N.png`
before-and-after crops of the densest text on each page (stitched,
super-resolved, cleaned, rebuilt), `qa/sharpness.csv` per-page sharpness
scores, and `qa/spot-*.png` renders of the first, middle and last page of
the finished PDFs.

## Building

```
go build -o vid2text ./cmd/vid2text     # this system
scripts/build.sh                         # bare executables for all systems, into dist/
VERSION=v0.2.0 scripts/package.sh        # release bundles (zip / tar.gz) for all systems
go test ./...
```

Releases are built by GitHub Actions: pushing a tag such as `v0.2.0` runs
`.github/workflows/release.yml`, which tests, packages and publishes the
bundles. Every push is tested by `.github/workflows/ci.yml`.

`cmd/mktestvideo` generates a synthetic scrolling-book video for testing
(`go run ./cmd/mktestvideo -o test.mp4 -w 1920 -h 1080 -display 1150`).
Set `VID2TEXT_DEBUG=1` to log the motion measured for every frame.

## Tips

* Record with the page as wide as the screen allows and scroll steadily;
  more pixels per letter matters more than anything else.
* If pages are cut in the wrong places, try `-min-gap`, or `-page-height`
  for documents without gaps between pages.
* If a toolbar or overlay moves with the page, give the scrolling area with
  `-roi x,y,w,h`.
* `-method stitch` skips super-resolution (faster); `-step 2` uses every
  second frame.

Fonts: Liberation fonts, SIL Open Font License (`internal/fonts/files/LICENSE-OFL.txt`).
