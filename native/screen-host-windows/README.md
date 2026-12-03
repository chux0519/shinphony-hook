# screen-host-windows

The Windows side of the Hook's remote screen (engine C protocol, see
`docs/screen-protocol.md` once it lands): capture, encode, input and a
loopback server, as a static library, plus a small bench.

Built from Microsoft documentation only (DXGI Desktop Duplication, D3D11
video processor, Media Foundation hardware encoders, SendInput).

## Layout

| Path | What |
| --- | --- |
| `src/nal.cpp`, `src/video_math.cpp` | Platform-independent: Annex B to length-prefixed NAL units, parameter sets, picture size, percentiles. Unit tested (`tests/`). |
| `src/d3d.cpp` | The adapter/output of the primary display; a D3D11 device with video support. |
| `src/capture_dxgi.cpp` | Desktop Duplication: changed pictures, dirty/move rects, pointer position and shape. Attaches to the input desktop first; the secure desktop (lock screen, UAC) reports unavailable. |
| `src/convert_d3d.cpp` | BGRA to NV12 (BT.709, limited range) with scaling, on the GPU, into a ring of textures. |
| `src/encoder_mf.cpp` | Asynchronous hardware MFT on the same adapter: HEVC, else H.264; low latency, no B-frames, peak-constrained VBR (1.5x peak), keyframe every 4 s or on request. |
| `bench/` | `screen_host_bench`: capture -> convert -> encode for N seconds, one JSON line of results. |

## Build (on Windows, Visual Studio 2022 or later with C++ tools, CMake, Ninja)

```
tool\build.cmd            :: Release; configures, builds, runs the unit tests
```

## Bench

Desktop Duplication needs the signed-in user's desktop, so the bench must run
in the interactive session, not in an SSH session.
`tool\run_interactive.ps1` runs it through a temporary scheduled task
(interactive, limited rights) and prints the result:

```
powershell -NoProfile -ExecutionPolicy Bypass -File tool\run_interactive.ps1 ^
  -Exe %CD%\build\screen_host_bench.exe ^
  -Arguments "--seconds 8 --max 1920x1080 --out %CD%\build\bench.json" ^
  -OutFile %CD%\build\bench.json
```

Options: `--seconds N`, `--fps N` (default 60), `--max WxH` (0x0 = native),
`--codec auto|hevc|h264`, `--mbps N` (default: engine C's size rule, 0.1
bit/pixel at 30 fps, at most 20 Mbit/s), `--animate none|box|full` (a test
pattern window, scrolling text and a moving bar, that never takes focus),
`--dump FILE` (Annex B stream), `--trace FILE` (per-frame submit/output
times), and tuning switches `--rc`, `--low-latency`, `--mf-low-latency`,
`--realtime`, `--qvs`, `--gpu-sync`, `--flush`, `--timer1ms`.

`captureToEncodedMs` runs from `AcquireNextFrame` returning to the encoded
access unit; `presentToEncodedMs` from DXGI's `LastPresentTime`. CPU is the
bench process, test pattern painting included (the `full` pattern paints the
whole screen with GDI and dominates it).

### Results: Windows 11, AMD Radeon integrated graphics, 2560x1440 at 60 Hz

8 s each, `--rc 1` (now the default), test pattern window.

| codec | size | pattern | target fps | fps | Mbit/s (target) | capture->encoded p50 / p95 / max ms |
| --- | --- | --- | --- | --- | --- | --- |
| HEVC | 1920x1080 | box | 60 | 58.2 | 6.04 (6.22) | 17.3 / 32.8 / 34.8 |
| HEVC | 1920x1080 | box | 30 | 30.0 | 6.30 (6.22) | 34.1 / 50.8 / 66.5 |
| HEVC | 1920x1080 | full | 60 | 59.2 | 6.14 (6.22) | 17.5 / 29.5 / 35.4 |
| HEVC | 2560x1440 | box | 60 | 58.6 | 10.81 (11.06) | 17.3 / 28.4 / 34.6 |
| HEVC | 2560x1440 | full | 60 | 58.8 | 10.92 (11.06) | 17.4 / 30.3 / 49.9 |
| HEVC | 2560x1440 | full | 30 | 29.9 | 6.44 (11.06) | 34.1 / 51.0 / 59.8 |
| H.264 | 1920x1080 | box | 60 | 53.7 | 5.59 (6.22) | 28.4 / 35.7 / 37.7 |
| H.264 | 1920x1080 | full | 60 | 53.1 | 5.52 (6.22) | 28.7 / 35.6 / 39.2 |
| H.264 | 2560x1440 | box | 60 | 53.8 | 9.93 (11.06) | 28.7 / 35.6 / 37.5 |
| H.264 | 2560x1440 | full | 60 | 53.4 | 9.88 (11.06) | 28.9 / 35.8 / 41.2 |

Findings on this GPU:
- **CBR overshoots about 3x** for HEVC with low-latency mode on (6.2 Mbit/s
  asked, 18.5 delivered, at any frame rate); peak-constrained VBR or the
  driver's default mode stays on target. H.264 CBR is on target.
- **Encode time is quantized to the display refresh**: submit -> output is one
  refresh (16.7 ms) in a steady 60 fps stream, and 2-5 refreshes (33-84 ms)
  for an isolated frame (2-5 fps input). The copy and the conversion are done
  on the GPU within about 1.6 ms; flushing the context, a 1 ms timer period,
  low-latency off, quality-vs-speed 0, `MF_LOW_LATENCY` off and
  `CODECAPI_AVEncCommonRealTime` (not supported by this encoder) do not
  change it. The encoder does not
  hold frames for the next input (output arrives without one).
- The encoder ignores the BT.709 colour attributes on the output type (no
  VUI colour description in the stream); the decoder must assume BT.709
  limited range for this host.
- Both streams decode cleanly (ffmpeg): HEVC Main / H.264 High, 4:2:0, no
  B-frames, parameter sets in every keyframe.
