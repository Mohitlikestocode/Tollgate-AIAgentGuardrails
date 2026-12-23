# The sixty second advert

`web/public/promo/tollgate-60s.html` is a sixty second advert for Tollgate that plays itself. It is a web page, not a
video file, so it stays in the repo as text, it is edited the way the rest of the site is edited, and it renders at
whatever resolution you record it at. Recording it gives you the MP4.

Every figure it shows comes from `bench/results/`. Nothing in it is estimated.

## Watch it

With the site running (`cd web && npm run dev`):

```
http://localhost:5173/promo/tollgate-60s.html
```

It starts on load and runs once, sixty seconds exactly.

| Key | Does |
|---|---|
| `R` | Replay from the start |
| `Space` | Pause and resume |
| `F` | Full screen |
| `H` | Hide the progress bar and the key hints, for recording |
| `←` `→` | Jump to the previous or next scene |

`seek(seconds)` is on the console too, which is the quick way to find a frame while cutting the longer video.

## Record it

1. Open the page, press `F` for full screen, then `H` to hide the progress bar and hints.
2. Start your recorder on the display, then press `R`. The first scene fades in from black, so a slightly early start
   costs nothing.
3. Stop after the end card fades.

The stage is a fixed 1920x1080 that scales to the window, so recording a 1080p display gives a pixel exact capture with
no resampling. On a larger display, record a 1920x1080 region.

Free recorders: OBS Studio on any platform, or Xbox Game Bar on Windows (`Win` + `G`).

The page has no audio. Narration goes on in whatever you edit with afterwards.

## The scenes

| Time | Scene | Point being made |
|---|---|---|
| 0:00 | A support reply with a customer phone number in it, redacted live | A rule reaches every agent at once |
| 0:07 | What the agents are trusted to do | The stakes are real money and real customer data |
| 0:15 | The step ladder: test quietly, 1, 5, 25, 100 | The idea, in one picture |
| 0:24 | A rollout with its four checks, one going over, then the rollback stamp | The product, doing the thing it exists to do |
| 0:39 | The seven services and the languages they are written in | It is a real system, not a wrapper |
| 0:48 | Three measured numbers | Claims are cheap, runs are not |
| 0:55 | End card | Where to get it |

## Changing it

Everything runs on one timeline. Each element carries the absolute second it starts at, as `--at`, and the CSS picks
that up with `[style*="--at"]`. To move a beat, change its `--at`. To add one, give the new element an `--at` and one
of the `a-up`, `a-in`, `a-pop` or `a-wipe` classes.

Scenes also carry `--dur`, which is how long they stay up before fading out. The scene fade is a single shared keyframe,
so scenes of different lengths still fade in and out over the same proportion of their time.

For the long-form narrated walkthrough, see [video-script.md](video-script.md).
