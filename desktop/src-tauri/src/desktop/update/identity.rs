//! Identity stays native. An update may only return to the same profile and Core directory.
use std::env;
use std::io;
use std::path::{Path, PathBuf, Prefix};
use std::process::Command;

use serde::{Deserialize, Serialize};
use starscode_desktop_bridge::Bridge;
use webview2_com::Microsoft::Web::WebView2::Win32::ICoreWebView2Environment7;
use windows::core::{Interface, PWSTR};
use windows_sys::Win32::Storage::FileSystem::GetDriveTypeW;
use windows_sys::Win32::System::WindowsProgramming::{DRIVE_FIXED, DRIVE_REMOVABLE};

use super::install::{local_data, wide};
use super::release::digest;
use super::{Failure, Result};

const HOME: &str = "STARSCODE_HOME";
const WEBVIEW: &str = "WEBVIEW2_USER_DATA_FOLDER";

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub(crate) struct Launch {
    cwd: PathBuf,
    home: Option<PathBuf>,
    webview: Option<PathBuf>,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub(crate) struct Identity {
    pub(super) launch: Launch,
    pub(super) endpoint: String,
    pub(super) profile: String,
}

fn local(path: &Path) -> Result<String> {
    let Some(std::path::Component::Prefix(prefix)) = path.components().next() else {
        return Err(Failure::Environment);
    };
    let (Prefix::Disk(letter) | Prefix::VerbatimDisk(letter)) = prefix.kind() else {
        return Err(Failure::Environment);
    };
    let root = wide(format!("{}:\\", letter as char));
    if !path.is_absolute()
        || !matches!(
            unsafe { GetDriveTypeW(root.as_ptr()) },
            DRIVE_FIXED | DRIVE_REMOVABLE
        )
    {
        return Err(Failure::Environment);
    }
    Bridge::update_directory(path).map_err(|_| Failure::Environment)
}

fn optional_directory(name: &str) -> Result<Option<PathBuf>> {
    match env::var(name) {
        Err(env::VarError::NotPresent) => Ok(None),
        Ok(value) if !value.is_empty() && value.trim() == value => Ok(Some(value.into())),
        _ => Err(Failure::Environment),
    }
}

impl Launch {
    // Read before Tauri or the ordinary cold-start path can create directories.
    pub(super) fn capture() -> Result<Self> {
        let launch = Self {
            cwd: env::current_dir().map_err(|_| Failure::Environment)?,
            home: optional_directory(HOME)?,
            webview: optional_directory(WEBVIEW)?,
        };
        local(&launch.cwd)?;
        match (&launch.home, &launch.webview) {
            (None, None) => (),
            (Some(home), Some(webview)) if local(home)? != local(webview)? => (),
            _ => return Err(Failure::Environment),
        }
        Ok(launch)
    }

    pub(super) fn bind(
        &self,
        webview: &tauri::webview::PlatformWebview,
        default: &Path,
    ) -> Result<String> {
        let environment = webview
            .environment()
            .cast::<ICoreWebView2Environment7>()
            .map_err(|_| Failure::Environment)?;
        let mut path = PWSTR::null();
        unsafe { environment.UserDataFolder(&mut path) }.map_err(|_| Failure::Environment)?;
        let standard = env::home_dir()
            .ok_or(Failure::Environment)?
            .join(".starscode");
        self.profile(
            Path::new(&webview2_com::take_pwstr(path)),
            default,
            &standard,
        )
    }

    fn profile(&self, actual: &Path, default: &Path, standard: &Path) -> Result<String> {
        let actual = local(actual)?;
        let default = local(default)?;
        match (&self.home, &self.webview) {
            (None, None) if actual == default => (),
            (Some(home), Some(webview)) if actual != default && actual == local(webview)? => {
                let home = local(home)?;
                if home == default {
                    return Err(Failure::Environment);
                }
                match Bridge::update_directory(standard) {
                    Ok(path) if path != home && path != actual => (),
                    Err(err) if err.kind() == io::ErrorKind::NotFound => (),
                    _ => return Err(Failure::Environment),
                }
            }
            _ => return Err(Failure::Environment),
        }
        Ok(actual)
    }

    pub(super) fn apply(&self, command: &mut Command) {
        command.current_dir(&self.cwd);
        for (name, value) in [(HOME, &self.home), (WEBVIEW, &self.webview)] {
            if let Some(path) = value {
                command.env(name, path);
            } else {
                command.env_remove(name);
            }
        }
    }
}

impl Identity {
    pub(super) fn new(launch: Launch, profile: String, bridge: &Bridge) -> Result<Self> {
        let identity = Self {
            launch,
            profile,
            endpoint: bridge.update_endpoint_key().to_owned(),
        };
        identity.verify(true)?;
        Ok(identity)
    }

    // v2.3.0 sends no mapping and only ever supported the default profile.
    // Its documented restart directory is the fixed installation directory.
    pub(super) fn default_230(dir: &Path) -> Result<Self> {
        if env::var_os(HOME).is_some() || env::var_os(WEBVIEW).is_some() {
            return Err(Failure::Environment);
        }
        let config: serde_json::Value =
            serde_json::from_str(include_str!("../../../tauri.conf.json"))
                .map_err(|_| Failure::Environment)?;
        let default =
            local_data()?.join(config["identifier"].as_str().ok_or(Failure::Environment)?);
        Ok(Self {
            launch: Launch {
                cwd: dir.to_owned(),
                home: None,
                webview: None,
            },
            profile: local(&default)?,
            endpoint: Bridge::update_environment_key().map_err(|_| Failure::Environment)?,
        })
    }

    pub(super) fn verify(&self, check_cwd: bool) -> Result<()> {
        // NSIS changes its own working directory. Never substitute it for the saved one.
        local(&self.launch.cwd)?;
        if (check_cwd && env::current_dir().map_err(|_| Failure::Environment)? != self.launch.cwd)
            || optional_directory(HOME)? != self.launch.home
            || optional_directory(WEBVIEW)? != self.launch.webview
            || self.launch.home.is_some() != self.launch.webview.is_some()
            || Bridge::update_environment_key().map_err(|_| Failure::Environment)? != self.endpoint
        {
            return Err(Failure::Environment);
        }
        if let (Some(home), Some(webview)) = (&self.launch.home, &self.launch.webview) {
            local(home)?;
            if local(webview)? != self.profile {
                return Err(Failure::Environment);
            }
        }
        Ok(())
    }

    pub(super) fn scope(&self) -> String {
        digest(format!("{}\0{}", self.endpoint, self.profile).as_bytes())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::ffi::OsStr;
    use std::fs;

    #[test]
    fn restart_explicitly_pins_cwd_and_both_variables_or_removes_both() {
        let temp = tempfile::tempdir().unwrap();
        let dir = temp.path();
        for isolated in [false, true] {
            let launch = Launch {
                cwd: dir.join("work space"),
                home: isolated.then(|| dir.join("配置")),
                webview: isolated.then(|| dir.join("WebView")),
            };
            let mut command = Command::new(dir.join("not-executed.exe"));
            launch.apply(&mut command);
            assert_eq!(command.get_current_dir(), Some(launch.cwd.as_path()));
            let values: std::collections::HashMap<_, _> = command.get_envs().collect();
            assert_eq!(values.len(), 2);
            assert_eq!(
                values[OsStr::new(HOME)],
                launch.home.as_deref().map(Path::as_os_str)
            );
            assert_eq!(
                values[OsStr::new(WEBVIEW)],
                launch.webview.as_deref().map(Path::as_os_str)
            );
            assert_eq!(command.get_args().len(), 0);
        }
    }

    #[test]
    fn profile_requires_the_actual_webview_and_separate_existing_directories() {
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path();
        let standard = root.join("standard");
        let default = root.join("default");
        let isolated = root.join("isolated");
        let home = root.join("home");
        for dir in [&standard, &default, &isolated, &home] {
            fs::create_dir(dir).unwrap();
        }
        let mut launch = Launch {
            cwd: root.to_owned(),
            home: None,
            webview: None,
        };
        assert_eq!(
            launch.profile(&default, &default, &standard),
            local(&default)
        );
        assert_eq!(
            launch.profile(&isolated, &default, &standard),
            Err(Failure::Environment)
        );
        launch.home = Some(home.clone());
        launch.webview = Some(isolated.clone());
        assert_eq!(
            launch.profile(&isolated, &default, &standard),
            local(&isolated)
        );
        assert_eq!(
            launch.profile(&default, &default, &standard),
            Err(Failure::Environment)
        );
        launch.home = Some(standard.clone());
        assert_eq!(
            launch.profile(&isolated, &default, &standard),
            Err(Failure::Environment)
        );
        launch.home = Some(home);
        launch.webview = Some(default.clone());
        assert_eq!(
            launch.profile(&default, &default, &standard),
            Err(Failure::Environment)
        );
    }

    #[test]
    fn only_existing_paired_local_paths_can_resume_the_original_endpoint() {
        const ACTION: &str = "STARSCODE_TEST_UPDATE_IDENTITY";
        if let Ok(action) = env::var(ACTION) {
            if action == "invalid" {
                assert_eq!(Launch::capture(), Err(Failure::Environment));
                return;
            }
            let launch = Launch::capture().unwrap();
            let exe = launch.cwd.join("unused.exe");
            let bridge = Bridge::with_config_directory(
                launch.home.as_ref().unwrap().to_str().unwrap(),
                exe.clone(),
            )
            .unwrap();
            let profile = local(launch.webview.as_ref().unwrap()).unwrap();
            let mut identity = Identity::new(launch, profile, &bridge).unwrap();
            assert!(Bridge::after_update(exe.clone(), &identity.endpoint).is_ok());
            identity.launch.cwd = identity.launch.home.clone().unwrap();
            assert_eq!(identity.verify(true), Err(Failure::Environment));
            assert_eq!(identity.verify(false), Ok(()));
            identity.endpoint = "0".repeat(64);
            assert_eq!(identity.verify(false), Err(Failure::Environment));
            assert!(Bridge::after_update(exe, &identity.endpoint).is_err());
            return;
        }
        let temp = tempfile::tempdir().unwrap();
        let root = temp.path();
        let home = root.join("home");
        let webview = root.join("data folder");
        let missing = root.join("absent");
        fs::create_dir(&home).unwrap();
        fs::create_dir(&webview).unwrap();
        for (action, config, profile) in [
            ("ok", Some(&home), Some(&webview)),
            ("invalid", None, Some(&webview)),
            ("invalid", Some(&home), None),
            ("invalid", Some(&home), Some(&home)),
            ("invalid", Some(&missing), Some(&webview)),
            ("invalid", Some(&PathBuf::from("")), Some(&webview)),
            ("invalid", Some(&home), Some(&PathBuf::from("data folder"))),
        ] {
            let mut child = Command::new(env::current_exe().unwrap());
            child.arg("--exact").arg("desktop::update::identity::tests::only_existing_paired_local_paths_can_resume_the_original_endpoint")
                .current_dir(root).env(ACTION,action).env_remove(HOME).env_remove(WEBVIEW);
            if let Some(path) = config {
                child.env(HOME, path);
            }
            if let Some(path) = profile {
                child.env(WEBVIEW, path);
            }
            let result = child.output().unwrap();
            assert!(
                result.status.success(),
                "{}",
                String::from_utf8_lossy(&result.stdout)
            );
        }
        assert!(!missing.exists());
    }
}
