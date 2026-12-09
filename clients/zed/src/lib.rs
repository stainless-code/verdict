//! Zed extension that runs `verdict lsp`.
//!
//! The extension finds a `verdict` you installed and never downloads one: it
//! makes no network request, fetches no release, and runs nothing itself. Zed
//! launches the command this returns.

use std::collections::HashMap;

use zed_extension_api::{self as zed, settings::LspSettings, LanguageServerId, Result};

/// The language server's name in `extension.toml` and under `lsp` in the
/// user's `settings.json`.
const SERVER_NAME: &str = "verdict";

/// Where the install instructions live, named in the error when no binary is
/// found.
const INSTALL_URL: &str = "https://github.com/stainless-code/verdict#install";

/// The arguments `verdict` is started with unless the user set `arguments`.
const DEFAULT_ARGS: [&str; 1] = ["lsp"];

/// What `lsp.verdict.binary` in `settings.json` holds: `path`, `arguments` and
/// `env`, each optional.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
struct Configured {
    path: Option<String>,
    arguments: Option<Vec<String>>,
    env: Option<HashMap<String, String>>,
}

/// The command Zed is asked to launch.
#[derive(Debug, Clone, PartialEq, Eq)]
struct Launch {
    command: String,
    args: Vec<String>,
    env: Vec<(String, String)>,
}

/// Picks the binary: the configured path, else `verdict` on `PATH`, else an
/// error naming the install docs. `on_path` is only asked when no path is
/// configured. A blank path counts as unset, so an empty setting falls through
/// to `PATH` instead of launching nothing. Given a non-empty `arguments`, they
/// replace the default `lsp` outright; the user owns the argv then. An empty
/// list counts as unset the same way, because `verdict` with no argv only
/// prints usage and exits. The environment is sorted so the same settings
/// always give the same command.
fn resolve(
    configured: Configured,
    on_path: impl FnOnce() -> Option<String>,
) -> Result<Launch, String> {
    let Configured {
        path,
        arguments,
        env,
    } = configured;
    let command = match path.filter(|p| !p.trim().is_empty()) {
        Some(path) => path,
        None => on_path().ok_or_else(|| {
            format!(
                "verdict is not installed: `verdict` is not on PATH and no \
                 `lsp.verdict.binary.path` is set. Install it first: {INSTALL_URL}"
            )
        })?,
    };
    let args = arguments
        .filter(|args| !args.is_empty())
        .unwrap_or_else(|| DEFAULT_ARGS.map(String::from).to_vec());
    let mut env: Vec<(String, String)> = env.unwrap_or_default().into_iter().collect();
    env.sort();
    Ok(Launch { command, args, env })
}

struct VerdictExtension;

impl zed::Extension for VerdictExtension {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _language_server_id: &LanguageServerId,
        worktree: &zed::Worktree,
    ) -> Result<zed::Command> {
        // Zed answers a server with no settings as the defaults, so an error here
        // is a real failure to read them. Say so, instead of letting it read as
        // a missing install.
        let binary = LspSettings::for_worktree(SERVER_NAME, worktree)
            .map_err(|err| format!("could not read the `lsp.verdict` settings: {err}"))?
            .binary;
        let configured = binary
            .map(|b| Configured {
                path: b.path,
                arguments: b.arguments,
                env: b.env.map(|env| env.into_iter().collect()),
            })
            .unwrap_or_default();
        let launch = resolve(configured, || worktree.which(SERVER_NAME))?;
        Ok(zed::Command {
            command: launch.command,
            args: launch.args,
            env: launch.env,
        })
    }
}

zed::register_extension!(VerdictExtension);

#[cfg(test)]
mod tests {
    use super::*;

    fn lsp() -> Vec<String> {
        vec!["lsp".to_string()]
    }

    #[test]
    fn configured_path_wins_over_path_lookup() {
        let configured = Configured {
            path: Some("/opt/verdict/bin/verdict".into()),
            ..Configured::default()
        };
        let launch = resolve(configured, || panic!("PATH must not be searched")).unwrap();
        assert_eq!(launch.command, "/opt/verdict/bin/verdict");
        assert_eq!(launch.args, lsp());
        assert!(launch.env.is_empty());
    }

    #[test]
    fn falls_back_to_path_without_a_configured_path() {
        let launch = resolve(Configured::default(), || Some("/usr/bin/verdict".into())).unwrap();
        assert_eq!(launch.command, "/usr/bin/verdict");
        assert_eq!(launch.args, lsp());
    }

    #[test]
    fn blank_path_is_unset() {
        let configured = Configured {
            path: Some("  ".into()),
            ..Configured::default()
        };
        let launch = resolve(configured, || Some("/usr/bin/verdict".into())).unwrap();
        assert_eq!(launch.command, "/usr/bin/verdict");
    }

    #[test]
    fn missing_binary_names_the_install_docs() {
        let err = resolve(Configured::default(), || None).unwrap_err();
        assert_eq!(
            err,
            "verdict is not installed: `verdict` is not on PATH and no \
             `lsp.verdict.binary.path` is set. Install it first: \
             https://github.com/stainless-code/verdict#install"
        );
    }

    #[test]
    fn configured_arguments_replace_the_default() {
        let configured = Configured {
            arguments: Some(vec!["lsp".into(), "--read-only".into()]),
            ..Configured::default()
        };
        let launch = resolve(configured, || Some("verdict".into())).unwrap();
        assert_eq!(
            launch.args,
            vec!["lsp".to_string(), "--read-only".to_string()]
        );
    }

    #[test]
    fn empty_arguments_fall_back_to_the_default() {
        let configured = Configured {
            arguments: Some(vec![]),
            ..Configured::default()
        };
        let launch = resolve(configured, || Some("verdict".into())).unwrap();
        assert_eq!(launch.args, lsp());
    }

    #[test]
    fn configured_env_is_passed_sorted() {
        let env: HashMap<String, String> = ["E", "B", "D", "A", "F", "C", "H", "G"]
            .iter()
            .map(|k| (k.to_string(), k.to_lowercase()))
            .collect();
        let configured = Configured {
            path: Some("verdict".into()),
            env: Some(env),
            ..Configured::default()
        };
        let launch = resolve(configured, || None).unwrap();
        assert_eq!(launch.env.len(), 8);
        assert!(launch.env.windows(2).all(|w| w[0].0 < w[1].0));
        assert_eq!(launch.env[0], ("A".to_string(), "a".to_string()));
    }
}
