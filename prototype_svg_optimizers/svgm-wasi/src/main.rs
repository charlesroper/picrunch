// Throwaway WASI Preview 1 CLI wrapper around svgm-core for prototype evaluation.
// Supports only the minimal flags needed by picrunch's wasm.go harness.

use std::env;
use std::fs;
use std::process;

use svgm_core::{Config, Preset, optimize_with_config};

fn fail(msg: &str) -> ! {
    eprintln!("svgm-wasi: {msg}");
    process::exit(1);
}

fn main() {
    let mut preset = Preset::Default;
    let mut pass_overrides = std::collections::HashMap::new();
    let mut out_path: Option<String> = None;
    let mut in_path: Option<String> = None;

    let mut args = env::args().skip(1);
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--no-config" | "--quiet" | "-q" => {}
            "--preset" => {
                let val = args.next().unwrap_or_else(|| fail("missing value for --preset"));
                preset = match val.as_str() {
                    "default" => Preset::Default,
                    "safe" => Preset::Safe,
                    other => fail(&format!("unknown preset: {other}")),
                };
            }
            "--disable" => {
                let name = args.next().unwrap_or_else(|| fail("missing value for --disable"));
                pass_overrides.insert(name, false);
            }
            "-o" | "--output" => {
                let val = args.next().unwrap_or_else(|| fail("missing value for -o"));
                out_path = Some(val);
            }
            "--help" | "-h" => {
                eprintln!("usage: svgm-wasi [--no-config] [--quiet] [--preset default|safe] [--disable <pass>]... -o <out> <in>");
                return;
            }
            s if s.starts_with('-') => fail(&format!("unknown flag: {s}")),
            _ => {
                if in_path.is_some() {
                    fail("multiple input paths are not supported");
                }
                in_path = Some(arg);
            }
        }
    }

    let in_path = in_path.unwrap_or_else(|| fail("missing input path"));
    let out_path = out_path.unwrap_or_else(|| fail("missing -o output path"));

    let input = fs::read_to_string(&in_path)
        .unwrap_or_else(|e| fail(&format!("read {in_path}: {e}")));

    let cfg = Config {
        preset,
        precision: None,
        pass_overrides,
    };

    let result = optimize_with_config(&input, &cfg)
        .unwrap_or_else(|e| fail(&format!("optimize {in_path}: {e}")));

    fs::write(&out_path, result.data.as_bytes())
        .unwrap_or_else(|e| fail(&format!("write {out_path}: {e}")));
}
