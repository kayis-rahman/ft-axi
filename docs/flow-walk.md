# A walk video with Google Flow

`ft-axi flow walk` makes a video of a walk, such as through a house, from a preview video of it, for instance a render of a block model. Every 4 seconds of the preview it takes a still and restyles it in Flow from a picture of that room. It then generates a 4-second clip from each still to the next, joins the clips to the preview's length, silent, and writes each room's name on it.

The camera follows the preview only roughly between stills, and a stretch between two quite different stills can show both views through each other.

## What it needs

- [Flow](https://flow.google.com) signed in on a [browser profile](settings.md) from the settings file, and a project in it that asks before it generates. The command opens a tab of its own there and closes it afterwards.
- [agent-browser](https://github.com/vercel-labs/agent-browser), `ffmpeg` and `ffprobe` on the `PATH`.

It drives Flow's web page, which Google can change at any time. A run that no longer finds a button stops and saves a screenshot in the work folder.

## The job file

```json
{
  "video": "preview.mp4",
  "out": "walk.mp4",
  "flow": {
    "profile": "work",
    "project": "https://flow.google.com/project/your-project-id",
    "image_model": "the image model's name as Flow shows it",
    "video_model": "the video model's name as Flow shows it",
    "clip_credits": 12
  },
  "stills": [
    {"look": "rooms/entrance.jpg"},
    {"look": "rooms/living.jpg", "note": "A flat black rectangle on a wall is a switched-off television."}
  ],
  "rooms": [
    {"from": 0, "name": "Main entrance"},
    {"from": 5, "name": "Living room"}
  ]
}
```

- Paths are relative to the job file.
- `clip_credits` is what Flow asks for one 4-second clip. A clip quoted at any other price is not approved, and the run stops.
- `stills` has one entry per still, in order: the picture that gives its materials and light, and an optional note about what that frame shows. `plan` says how many the video needs: one every 4 seconds and one at the end.
- `rooms` gives each name and the second it shows from, until the next one. Leave it out for no words.
- An unknown key is an error.

## Running it

```sh
ft-axi flow walk plan walk.json                                 # free: the stills, the times and the credits
ft-axi flow walk stills walk.json --owner KEY-1                 # no credits, within Flow's daily image limit
ft-axi flow walk clips walk.json --owner KEY-1 --max-credits 400 # spends credits: ask the account's owner first
ft-axi flow walk join walk.json                                 # free
```

Everything made is kept in `walk.work` beside the job file (the job file's name, with `.work`), and each command does only what is missing. Look at the stills before you generate clips. To retake a still, delete its `stillNN.png`, and the clips on both sides of it (`clipNN.mp4` and `clipNN.sent`) if they were made.

A clip's `clipNN.sent` marker is written just before its credits are approved. If the run then fails to download it, later runs leave it alone and never pay for it again: save the video from the Flow project as `clipNN.mp4`, or delete the marker to pay for a new one. Do not choose "Always approve in project" in Flow: the run could then no longer check a price.

Afterwards, record the balance Flow shows with `ft-axi flow record` ([Flow credit balance](flow.md)).
