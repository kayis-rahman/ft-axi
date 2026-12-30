# Contact sheets

`bin/fm-sheet` (also `ft-axi sheet`) puts several pictures, or frames of a video, on one labelled contact sheet that costs one picture read. It drops near-identical frames and prints each tile's full-size path. It costs nothing and spends no compute units.

```sh
bin/fm-sheet -out sheet.png picture...
bin/fm-sheet -out sheet.png -video clip.mp4 -at 0,2.5,1:05
```

`-video` needs `ffmpeg`. The output is a `.png` or `.jpg`. `--help` lists the rules. Open a tile's printed full-size path only when it is too small to judge.
