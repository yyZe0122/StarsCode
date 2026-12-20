//! Profile preferences and one verified package. No URLs, release notes or launch paths.
use std::fs::{self, File};
use std::io::{self, Read, Write};
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};
use time::{OffsetDateTime, UtcOffset};
use windows_sys::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_REPARSE_POINT, FILE_FLAG_OPEN_REPARSE_POINT, FILE_SHARE_READ,
};

use super::install::{HistoryLock, local_data};
use super::package::{self, Installer};
use super::release::{digest, valid_digest, version};
use super::{Failure, Offer, Result, random};

const STATE: &str = "state.json";
const PACKAGE: &str = "verified.exe";

pub(super) mod utc {
    use super::*;
    use time::format_description::well_known::Rfc3339;

    pub fn serialize<S: serde::Serializer>(
        at: &Option<OffsetDateTime>,
        serializer: S,
    ) -> std::result::Result<S::Ok, S::Error> {
        at.map(|v| v.format(&Rfc3339))
            .transpose()
            .map_err(serde::ser::Error::custom)?
            .serialize(serializer)
    }

    pub fn deserialize<'de, D: serde::Deserializer<'de>>(
        input: D,
    ) -> std::result::Result<Option<OffsetDateTime>, D::Error> {
        Option::<String>::deserialize(input)?
            .map(|v| OffsetDateTime::parse(&v, &Rfc3339))
            .transpose()
            .map_err(serde::de::Error::custom)
    }
}

#[derive(Clone, Copy, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub(super) enum UpdateMode {
    #[default]
    AutoDownload,
    CheckOnly,
    Manual,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
struct Package {
    version: String,
    digest: String,
}

impl Package {
    fn of(offer: &Offer) -> Result<Self> {
        // The parsed release includes the sorted nine assets (including the
        // detached signature's digest), release ID, date and normalized body.
        let bytes =
            serde_json::to_vec(&(&offer.install, &offer.release, offer.release.fingerprint()))
                .map_err(|_| Failure::Storage)?;
        Ok(Self {
            version: offer.release.latest().to_owned(),
            digest: digest(&bytes),
        })
    }
}

#[derive(Clone, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub(super) struct Preferences {
    pub mode: UpdateMode,
    #[serde(with = "utc")]
    pub checked_at: Option<OffsetDateTime>,
    #[serde(with = "utc")]
    pub retry_at: Option<OffsetDateTime>,
    #[serde(deserialize_with = "Option::deserialize")]
    package: Option<Package>,
}

impl Preferences {
    pub fn limited(&self) -> bool {
        self.retry_at
            .is_some_and(|at| at > OffsetDateTime::now_utc())
    }

    fn parse(data: &[u8]) -> Result<Self> {
        let value: Self = serde_json::from_slice(data).map_err(|_| Failure::Storage)?;
        if [value.checked_at, value.retry_at]
            .into_iter()
            .flatten()
            .any(|t| t.offset() != UtcOffset::UTC)
            || value
                .package
                .as_ref()
                .is_some_and(|p| version(&p.version).is_none() || !valid_digest(&p.digest))
        {
            return Err(Failure::Storage);
        }
        Ok(value)
    }
}

#[derive(Clone)]
pub(super) struct Store {
    dir: PathBuf,
    mutex: String,
}

impl Store {
    pub fn open(scope: &str) -> Result<(Self, Preferences)> {
        Self::open_in(&local_data()?, scope)
    }

    pub(super) fn open_in(root: &Path, scope: &str) -> Result<(Self, Preferences)> {
        let store = Self {
            dir: root.join(format!("StarsCode-Updates-{scope}")),
            mutex: format!(r"Global\StarsCodeDesktopCache-{scope}"),
        };
        let _guard = store.lock()?;
        let state = match fs::symlink_metadata(&store.dir) {
            Ok(meta)
                if meta.is_dir() && meta.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT == 0 =>
            {
                store.read()?
            }
            Err(err) if err.kind() == io::ErrorKind::NotFound => {
                package::private_directory(&store.dir).map_err(|_| Failure::Storage)?;
                let state = Preferences::default();
                store.write(&state)?;
                state
            }
            _ => return Err(Failure::Storage),
        };
        Ok((store, state))
    }

    fn lock(&self) -> Result<HistoryLock> {
        HistoryLock::acquire(&self.mutex).map_err(|_| Failure::Storage)
    }

    // Called only with the profile mutex. An existing directory with no
    // readable state is not a first use and must never enable auto-download.
    fn read(&self) -> Result<Preferences> {
        let mut file = File::options()
            .read(true)
            .share_mode(FILE_SHARE_READ)
            .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
            .open(self.dir.join(STATE))
            .map_err(|_| Failure::Storage)?;
        let meta = file.metadata().map_err(|_| Failure::Storage)?;
        if !meta.is_file()
            || meta.len() > 4096
            || meta.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
        {
            return Err(Failure::Storage);
        }
        let mut data = Vec::new();
        file.read_to_end(&mut data).map_err(|_| Failure::Storage)?;
        Preferences::parse(&data)
    }

    fn write(&self, state: &Preferences) -> Result<()> {
        let data = serde_json::to_vec(state).map_err(|_| Failure::Storage)?;
        let temp = self.dir.join(format!("{}.tmp", random()?));
        let mut file = File::options()
            .create_new(true)
            .write(true)
            .share_mode(0)
            .open(&temp)
            .map_err(|_| Failure::Storage)?;
        let result = file.write_all(&data).and_then(|_| file.sync_all());
        drop(file);
        if result
            .and_then(|_| fs::rename(&temp, self.dir.join(STATE)))
            .is_err()
        {
            let _ = fs::remove_file(&temp);
            return Err(Failure::Storage);
        }
        Ok(())
    }

    pub fn edit(&self, change: impl FnOnce(&mut Preferences)) -> Result<Preferences> {
        let _guard = self.lock()?;
        let mut state = self.read()?;
        let old = state.clone();
        change(&mut state);
        if old != state {
            self.write(&state)?;
        }
        Ok(state)
    }

    fn clear(&self, mut state: Preferences) -> Result<()> {
        if state.package.take().is_none() {
            return Ok(());
        }
        self.write(&state)?;
        match fs::remove_file(self.dir.join(PACKAGE)) {
            Ok(()) => Ok(()),
            Err(err) if err.kind() == io::ErrorKind::NotFound => Ok(()),
            Err(_) => Err(Failure::Storage),
        }
    }

    pub fn discard(&self, expected: Option<&Offer>) -> Result<()> {
        let _guard = self.lock()?;
        let state = self.read()?;
        if let (Some(offer), Some(saved)) = (expected, &state.package)
            && *saved != Package::of(offer)?
        {
            // A second window has already published a different release.
            return Ok(());
        }
        self.clear(state)
    }

    pub fn cached(&self, offer: &Offer) -> Result<Option<File>> {
        let _guard = self.lock()?;
        let state = self.read()?;
        let Some(saved) = &state.package else {
            return Ok(None);
        };
        let expected = Package::of(offer)?;
        if *saved != expected {
            if version(&saved.version) > version(&expected.version) {
                return Err(Failure::Changed);
            }
            let changed = saved.version == expected.version;
            self.clear(state)?;
            return if changed {
                Err(Failure::Changed)
            } else {
                Ok(None)
            };
        }
        package::verified(&self.dir.join(PACKAGE), &offer.release).map(Some)
    }

    pub fn publish(
        &self,
        offer: &Offer,
        installer: Installer,
        check: impl FnOnce(&Preferences) -> Result<()>,
    ) -> Result<()> {
        let package = Package::of(offer)?;
        let _guard = self.lock()?;
        let mut state = self.read()?;
        check(&state)?;
        installer.publish(&self.dir.join(PACKAGE))?;
        state.package = Some(package);
        if let Err(e) = self.write(&state) {
            let _ = fs::remove_file(self.dir.join(PACKAGE));
            return Err(e);
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::super::{
        Installation,
        tests::{metadata, parse},
    };
    use super::*;
    use serde_json::json;

    #[test]
    fn modes_times_and_backoff_survive_reopen_without_crossing_profiles() {
        let tmp = tempfile::tempdir().unwrap();
        let scope = random().unwrap();
        let open = || Store::open_in(tmp.path(), &scope).unwrap();
        let (store, initial) = open();
        assert_eq!(initial.mode, UpdateMode::AutoDownload);
        let now = OffsetDateTime::now_utc();
        for mode in [
            UpdateMode::Manual,
            UpdateMode::CheckOnly,
            UpdateMode::AutoDownload,
        ] {
            let next = store
                .edit(|p| {
                    p.mode = mode;
                    p.checked_at = Some(now);
                    p.retry_at = Some(now + super::super::HOUR);
                })
                .unwrap();
            assert_eq!(open().1, next);
            assert!(next.limited());
            assert!(matches!(
                super::super::allowed_request(&next),
                Err(Failure::RateLimited(_))
            ));
            assert_eq!(
                Store::open_in(tmp.path(), &random().unwrap()).unwrap().1,
                initial
            );
        }
        let (other, _) = open();
        other.edit(|p| p.mode = UpdateMode::Manual).unwrap();
        store.edit(|p| p.checked_at = Some(now)).unwrap();
        assert_eq!(open().1.mode, UpdateMode::Manual);
    }

    #[test]
    fn unreadable_incomplete_or_damaged_state_never_reenables_downloads() {
        let tmp = tempfile::tempdir().unwrap();
        let scope = random().unwrap();
        let (store, _) = Store::open_in(tmp.path(), &scope).unwrap();
        let path = store.dir.join(STATE);
        let reject = || {
            assert_eq!(
                Store::open_in(tmp.path(), &scope).err(),
                Some(Failure::Storage)
            )
        };
        let lock = File::options()
            .read(true)
            .share_mode(0)
            .open(&path)
            .unwrap();
        reject();
        drop(lock);
        let base = serde_json::to_value(Preferences::default()).unwrap();
        for (field, value) in [
            ("mode", json!("on")),
            ("checked_at", json!("yesterday")),
            ("retry_at", json!("2026-01-01T01:00:00+01:00")),
            ("package", json!({"version":"1.2.3","digest":"bad"})),
            ("unexpected", json!(true)),
        ] {
            let mut data = base.clone();
            data[field] = value;
            fs::write(&path, data.to_string()).unwrap();
            reject();
        }
        for key in ["mode", "checked_at", "retry_at", "package"] {
            let mut data = base.clone();
            data.as_object_mut().unwrap().remove(key);
            fs::write(&path, data.to_string()).unwrap();
            reject();
        }
        fs::remove_file(path).unwrap();
        reject();
    }

    #[test]
    fn a_verified_pe_survives_reopen_but_is_never_used_as_the_staged_installer() {
        // Use this test binary only as PE data. No installed image, network
        // access, signing key or ShellExecute is involved in this cache test.
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path();
        let source = std::env::current_exe().unwrap();
        let version = package::product_version(&source).unwrap();
        let data = fs::read(source).unwrap();
        let mut meta: serde_json::Value =
            serde_json::from_str(&metadata().0.to_string().replace("2.10.0", &version)).unwrap();
        let asset = meta["assets"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|a| a["name"].as_str().unwrap().ends_with(".exe"))
            .unwrap();
        asset["size"] = json!(data.len());
        asset["digest"] = json!(format!("sha256:{}", digest(&data)));
        let offer = Offer {
            install: Installation {
                dir: root.to_owned(),
                current: "0.0.0".into(),
                desktop_sha256: "a".repeat(64),
                core_sha256: "b".repeat(64),
            },
            release: super::super::Release::parse(
                &serde_json::to_vec(&meta).unwrap(),
                [0; 3],
                None,
            )
            .unwrap()
            .unwrap(),
        };
        let scope = random().unwrap();
        let open = || Store::open_in(root, &scope).unwrap().0;
        let store = open();
        let download = || {
            Installer::stage(root, &offer.release, |out| {
                out.write_all(&data).unwrap();
                Ok(())
            })
            .unwrap()
        };
        let cancelled = download();
        let first = cancelled.path().to_owned();
        assert_eq!(
            store.publish(&offer, cancelled, |_| Err(Failure::Cancelled)),
            Err(Failure::Cancelled)
        );
        assert!(!first.exists());
        assert!(store.cached(&offer).unwrap().is_none());
        store.publish(&offer, download(), |_| Ok(())).unwrap();
        drop(store);
        let store = open();
        let verified = store.dir.join(PACKAGE);
        let occupying = File::options()
            .read(true)
            .share_mode(0)
            .open(&verified)
            .unwrap();
        assert_eq!(store.cached(&offer).err(), Some(Failure::Busy));
        drop(occupying);
        let mut cached = store.cached(&offer).unwrap().unwrap();
        assert!(fs::remove_file(&verified).is_err());
        let staged = Installer::stage(root, &offer.release, |out| {
            io::copy(&mut cached, out).unwrap();
            Ok(())
        })
        .unwrap();
        assert_ne!(staged.path(), verified);
        assert_ne!(staged.path(), first);
        assert!(fs::remove_file(staged.path()).is_err());
        drop(staged);
        drop(cached);
        let mut zone = verified.as_os_str().to_owned();
        zone.push(":Zone.Identifier");
        fs::write(zone, b"ZoneId=0").unwrap();
        assert_eq!(store.cached(&offer).err(), Some(Failure::Package));
        store.discard(Some(&offer)).unwrap();
        assert!(!verified.exists());
    }

    #[test]
    fn verified_cache_key_covers_the_installation_and_all_release_assets() {
        let tmp = tempfile::tempdir().unwrap();
        let (store, _) = Store::open_in(tmp.path(), &random().unwrap()).unwrap();
        let (meta, _) = metadata();
        let offer = |value: &serde_json::Value| Offer {
            install: Installation {
                dir: tmp.path().to_owned(),
                current: "2.9.0".into(),
                desktop_sha256: "a".repeat(64),
                core_sha256: "b".repeat(64),
            },
            release: parse(value).unwrap(),
        };
        let original = Package::of(&offer(&meta)).unwrap();
        let mut different = offer(&meta);
        different.install.core_sha256 = "c".repeat(64);
        assert_ne!(Package::of(&different).unwrap(), original);
        for i in 0..9 {
            let mut changed = meta.clone();
            changed["assets"][i]["id"] = json!(100 + i);
            assert_ne!(Package::of(&offer(&changed)).unwrap(), original);
        }
        let mut changed = meta.clone();
        changed["id"] = json!(42);
        let cached = store.dir.join(PACKAGE);
        let unrelated = store.dir.join("other");
        fs::write(&unrelated, b"keep").unwrap();
        fs::write(&cached, b"tampered").unwrap();
        store.edit(|p| p.package = Some(original)).unwrap();
        store.discard(Some(&offer(&changed))).unwrap();
        assert!(cached.exists());
        assert_eq!(store.cached(&offer(&meta)).err(), Some(Failure::Package));
        assert_eq!(store.cached(&offer(&changed)).err(), Some(Failure::Changed));
        assert!(!cached.exists());
        assert!(store.cached(&offer(&meta)).unwrap().is_none());
        assert_eq!(fs::read(unrelated).unwrap(), b"keep");
    }
}
