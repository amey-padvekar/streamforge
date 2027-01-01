//! Shares this computer's screen with a StreamForge session.

#[cfg(not(target_os = "macos"))]
compile_error!("this agent only supports macOS so far; use the Go agent in cmd/agent");

mod agent;
mod control;
mod h264;
mod keys;
mod mac;
mod private;
mod proof;
mod protocol;
mod publish;

use anyhow::{Context, Result, ensure};
use control::Controller;
use mac::MacInjector;
use std::{env, io::stderr, os::unix::process::CommandExt, process::Command, sync::Arc};
use tokio::signal::unix::{SignalKind, signal};

#[tokio::main]
async fn main() -> Result<()> {
    tracing_subscriber::fmt().with_writer(stderr).init();
    let setting = |name: &str| env::var(name).with_context(|| format!("{name} is not set"));
    let settings = agent::Settings {
        url: session_url(&setting("SERVER_URL")?, &setting("SESSION_ID")?)?,
        token: setting("AGENT_TOKEN")?,
        keys: env::var("SESSION_KEY")
            .ok()
            .map(|key| proof::Keys::from_hex(&key))
            .transpose()?
            .map(Arc::new),
    };
    let mut input = None;
    if env::var("ALLOW_INPUT").is_ok_and(|v| v == "true") {
        match MacInjector::new() {
            Ok(injector) => input = Some(Controller::new(injector)),
            Err(error) => tracing::error!(%error, "remote input is off"),
        }
    }

    let mut terminate = signal(SignalKind::terminate())?;
    tokio::select! {
        stop = agent::run(&settings, &mut input) => match stop {
            agent::Stop::SessionEnded => tracing::info!("the session has ended"),
            // When its capture service restarts, macOS can leave a process unable to capture again.
            agent::Stop::CaptureBroken => {
                return Err(Command::new(env::current_exe()?).args(env::args_os().skip(1)).exec()).context("restarting failed");
            }
        },
        _ = tokio::signal::ctrl_c() => {}
        _ = terminate.recv() => {}
        () = parent_gone() => {}
    }
    if let Some(input) = &mut input {
        input.release_all();
    }
    Ok(())
}

/// Waits until the app that started this agent quits or crashes, so that sharing never goes on without its window.
/// The app keeps the other end of standard input open, and never writes to it.
async fn parent_gone() {
    if env::var("EXIT_WITH_PARENT").is_err() {
        return std::future::pending().await;
    }
    let (gone, wait) = tokio::sync::oneshot::channel();
    std::thread::spawn(move || {
        let _ = std::io::copy(&mut std::io::stdin(), &mut std::io::sink());
        let _ = gone.send(());
    });
    let _ = wait.await;
}

/// Accepts `http(s)://`, `ws(s)://` or a bare host.
fn session_url(server: &str, session: &str) -> Result<String> {
    let (scheme, rest) = server.trim().split_once("://").unwrap_or(("ws", server.trim()));
    let scheme = match scheme {
        "http" | "ws" => "ws",
        "https" | "wss" => "wss",
        other => anyhow::bail!("unsupported server URL scheme {other:?}"),
    };
    let rest = rest.trim_end_matches('/');
    ensure!(
        !rest.is_empty() && !rest.contains(['?', '#']),
        "SERVER_URL must be a host with an optional path"
    );
    ensure!(
        !session.is_empty() && session.chars().all(|c| c.is_ascii_alphanumeric() || c == '-'),
        "SESSION_ID is not valid"
    );
    Ok(format!("{scheme}://{rest}/ws/session/{session}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn session_urls() {
        assert_eq!(session_url("http://host:8080/", "ab1").unwrap(), "ws://host:8080/ws/session/ab1");
        assert_eq!(session_url("https://host/base", "ab1").unwrap(), "wss://host/base/ws/session/ab1");
        assert_eq!(session_url("host:1", "ab1").unwrap(), "ws://host:1/ws/session/ab1");
        assert!(session_url("ftp://host", "ab1").is_err());
        assert!(session_url("host", "../x").is_err());
    }
}
