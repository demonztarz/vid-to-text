Helper programs go here. The app's "Set up automatically" button fills
this folder for you on Windows. You can also put them here by hand, or
install them normally.

vid2text looks for them in this folder, in tools/bin, tools/ffmpeg/bin and
tools/tesseract, then next to vid2text itself, then on PATH.

Windows example:
  tools\ffmpeg.exe
  tools\ffprobe.exe
  tools\tesseract\tesseract.exe   (copy the whole Tesseract-OCR folder here,
                                   including its tessdata folder)

macOS / Linux example:
  tools/ffmpeg
  tools/ffprobe
  tools/tesseract   (installing with brew/apt is usually easier)

Run "vid2text doctor" to see what is found.
