# Manifest reference

Read this file when:

- parsing or explaining an unexpected `Manifest` output status,
- checking `bytes_out_total`, `missing_tools`, `metric_tool`, `max_bytes`, `budget_exceeded` or `target_missed` semantics, or
- inspecting the full JSON shape of a run report.

## Example Manifest

```json
{
  "ok": true,
  "mode": "fast",
  "workers": 1,
  "encoder_threads": 8,
  "files": 1,
  "bytes_in_total": 123456,
  "bytes_out_total": 98765,
  "items": [
    {
      "source": "photo.jpg",
      "bytes_in": 123456,
      "outputs": [
        {
          "target": "optimised/photo.jpg",
          "format": "jpeg",
          "pipeline": "mozjpeg-q80+ect-3",
          "bytes_out": 98765,
          "saved_pct": 20,
          "status": "optimised"
        }
      ]
    }
  ],
  "missing_tools": ["gifsicle"]
}
```

## Output statuses

| Status | Meaning |
| --- | --- |
| `optimised` | Written to `target`; strictly smaller than the source (and for an AVIF Variant, smaller than the WebP Variant from the same source; for a WebM Variant, smaller than the MP4 Variant from the same source). |
| `skipped` | Not improved. A skipped Variant has `bytes_out` `0` and no file is written. A skipped same-format Optimised output is copied unchanged in separate-output mode and left untouched with `-in-place`. |
| `skipped-larger-than-webp` | AVIF Variant was not smaller than the WebP Variant from the same source; not written, `bytes_out` `0`. |
| `skipped-larger-than-mp4` | WebM Variant was not smaller than the MP4 Variant from the same source; not written, `bytes_out` `0`. |
| `dry-run` | Reported under `-dry-run` with no encoding or file writes. |
| `error: <reason>` | Per-output failure. Sets `ok` to `false` and run exit code to `2`. |

## Field semantics

- **`ok`**: `true` only when no `items[].error` and no output with status `error: <reason>` occurred. Budget or perceptual target misses emit warnings and keep `ok: true` with exit code `0`.
- **`mode`**: `fast`, `max`, `perceptual`, `perceptual+max`, `lossless`, `budget`, `budget+max`, `budget+perceptual`, or `budget+perceptual+max`.
- **`max_bytes`**: parsed Byte budget ceiling in bytes when `-max-bytes` was passed; omitted otherwise.
- **`bytes_out_total`**: sum of `bytes_out` over every output whose status is `optimised` or `skipped`.
- **`missing_tools`**: lists absent encoders that affected this run — core tools, plus `cjxl` under `-lossless`, perceptual metric tools under `-perceptual` when absent, and `ffmpeg` under `-gif-video`. Other optional gaps appear only in `doctor`; mention them, but they do not fail the run.
- **`metric_tool`**: `ssimulacra2` or `dssim`, naming the perceptual metric tool that scored the run. Omitted unless `-perceptual` recorded a non-zero metric.
- **`budget_exceeded`**: `true` on an output when a participating Lane could not fit within `max_bytes` even at its minimum quality or colour count (best-effort smallest valid output committed, with a stderr warning). Omitted when within budget.
- **`target_missed`**: `true` on an output when `-max-bytes` and `-perceptual` were combined and the budget-winning candidate did not meet `-target` (with a stderr warning). Omitted otherwise.
