# Memory

`ft-axi memory` (`bin/fm-line-free`) lists what holds memory on this Mac and why each program is kept. It reads only: it closes and signals nothing, takes no options, and reads no environment.

```sh
bin/fm-line-free list
```

`list` prints JSON of finished tasks' kept programs, the stops they kept, each heavy-run line run with its memory, and each program of 256 MiB or more with its resident memory and the reason it is kept.
