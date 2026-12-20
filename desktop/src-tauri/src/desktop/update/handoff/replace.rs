//! The installer holds the setup mutex. Keep an independent copy of every old
//! file and registry value until a complete installation has been read back.
use std::fs::{self, File};
use std::io::Read;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::path::Path;

use sha2::{Digest, Sha256};
use windows_sys::Win32::Foundation::GENERIC_WRITE;
use windows_sys::Win32::Storage::FileSystem::{
    DELETE, FILE_ATTRIBUTE_REPARSE_POINT, FILE_FLAG_OPEN_REPARSE_POINT, FILE_SHARE_READ,
};

use super::super::hex;
use super::super::install::{Registry, checked_file};
use super::{CORE, Failure, GUI, Installation, Result};

#[cfg(test)]
mod tests;

const FILES: [&str; 4] = [CORE, "LICENSE", "Uninstall.exe", GUI];
const RECORD: &str = "registration.txt";

pub(super) trait Values {
    fn get(&self, name: &str) -> Result<String>;
    fn put(&self, name: &str, value: &str) -> Result<()>;
}

impl Values for Registry {
    fn get(&self, name: &str) -> Result<String> {
        self.read(name)?.ok_or(Failure::Installation)
    }
    fn put(&self, name: &str, value: &str) -> Result<()> {
        self.set(name, value)
    }
}

fn regular_hash(path: &Path) -> Result<String> {
    let mut file = File::options()
        .read(true)
        .share_mode(FILE_SHARE_READ)
        .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
        .open(path)
        .map_err(|_| Failure::Busy)?;
    let meta = file.metadata().map_err(|_| Failure::Installation)?;
    if !meta.is_file()
        || meta.len() == 0
        || meta.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT != 0
    {
        return Err(Failure::Installation);
    }
    let mut hash = Sha256::new();
    let mut buf = vec![0u8; 64 << 10];
    loop {
        let n = file.read(&mut buf).map_err(|_| Failure::Installation)?;
        if n == 0 {
            return Ok(hex(&hash.finalize()));
        }
        hash.update(&buf[..n]);
    }
}

pub(super) struct Batch {
    version: String,
    hashes: [String; 4],
}

impl Batch {
    pub(super) fn capture(install: &Installation) -> Result<Self> {
        let batch = Self {
            version: install.current.clone(),
            hashes: [
                install.core_sha256.clone(),
                regular_hash(&install.dir.join(FILES[1]))?,
                regular_hash(&install.dir.join(FILES[2]))?,
                install.desktop_sha256.clone(),
            ],
        };
        batch.files(&install.dir)?;
        Ok(batch)
    }

    fn values(&self) -> [(&'static str, &str); 3] {
        [
            ("DisplayVersion", &self.version),
            ("UpdateCoreSHA256", &self.hashes[0]),
            ("UpdateDesktopSHA256", &self.hashes[3]),
        ]
    }

    fn files(&self, dir: &Path) -> Result<Vec<File>> {
        FILES
            .iter()
            .zip(&self.hashes)
            .map(|(name, hash)| checked_file(&dir.join(name), hash))
            .collect()
    }

    fn copy(&self, src: &Path, dest: &Path) -> Result<()> {
        for name in FILES {
            fs::copy(src.join(name), dest.join(name)).map_err(|_| Failure::Installation)?;
        }
        self.files(dest)?;
        Ok(())
    }

    fn backup(&self, dir: &Path, backup: &Path) -> Result<()> {
        self.copy(dir, backup)?;
        let mut record = String::new();
        for (name, value) in self.values() {
            record.push_str(&format!("{name}={value}\n"));
        }
        let file = backup.join(RECORD);
        fs::write(&file, &record).map_err(|_| Failure::Installation)?;
        if fs::read_to_string(file).map_err(|_| Failure::Installation)? != record {
            return Err(Failure::Installation);
        }
        Ok(())
    }

    fn publish(
        &self,
        source: &Path,
        dir: &Path,
        registry: &impl Values,
        move_file: &impl Fn(&Path, &Path) -> std::io::Result<()>,
    ) -> Result<()> {
        // The GUI is always the first item withdrawn and the last published.
        match fs::remove_file(dir.join(GUI)) {
            Ok(()) => (),
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => (),
            Err(_) => return Err(Failure::Busy),
        }
        for name in FILES {
            move_file(&source.join(name), &dir.join(name)).map_err(|_| Failure::Installation)?;
        }
        for (name, value) in self.values() {
            registry.put(name, value)?;
        }
        Ok(())
    }

    pub(super) fn verify(
        &self,
        dir: &Path,
        registry: &impl Values,
        highest: &str,
    ) -> Result<Vec<File>> {
        if Path::new(&registry.get("InstallLocation")?) != dir
            || registry.get("UpdateHighest")? != highest
        {
            return Err(Failure::Changed);
        }
        for (name, value) in self.values() {
            if registry.get(name)? != value {
                return Err(Failure::Changed);
            }
        }
        self.files(dir)
    }
}

fn unoccupied(dir: &Path) -> Result<()> {
    for name in FILES {
        File::options()
            .access_mode(GENERIC_WRITE | DELETE)
            .share_mode(0)
            .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
            .open(dir.join(name))
            .map_err(|_| Failure::Busy)?;
    }
    Ok(())
}

#[derive(Debug, PartialEq, Eq)]
pub(super) enum Outcome {
    Updated,
    Restored,
    Repair,
    LaunchFailed,
    RestoredLaunchFailed,
}

pub(super) struct Switch<'a, R> {
    pub dir: &'a Path,
    pub registry: &'a R,
    pub highest: &'a str,
    pub old: &'a Batch,
    pub new: &'a Batch,
}

impl<R: Values> Switch<'_, R> {
    pub(super) fn run(
        &self,
        backup: &Path,
        quiet: impl Fn() -> bool,
        move_file: impl Fn(&Path, &Path) -> std::io::Result<()>,
        restart: impl FnOnce() -> Result<()>,
    ) -> Result<Outcome> {
        let dir = self.dir;
        let stage = dir.join(".install");
        self.old.verify(dir, self.registry, self.highest)?;
        self.new.files(&stage)?;
        if !quiet() {
            return Err(Failure::Busy);
        }
        unoccupied(dir)?;
        let publish = backup.join("publish");
        let owns_backup = fs::create_dir(backup).is_ok();
        let prepare = || {
            if !owns_backup {
                return Err(Failure::Installation);
            }
            self.old.backup(dir, backup)?;
            fs::create_dir(&publish).map_err(|_| Failure::Installation)?;
            // The staged GUI itself is running and must remain in .install.
            self.new.copy(&stage, &publish)?;
            self.old.verify(dir, self.registry, self.highest)?;
            unoccupied(dir)?;
            if !quiet() {
                return Err(Failure::Busy);
            }
            Ok(())
        };
        let activate = |batch: &Batch| {
            batch.publish(&publish, dir, self.registry, &move_file)?;
            batch.verify(dir, self.registry, self.highest)
        };
        let installed = match prepare() {
            Ok(()) => match activate(self.new) {
                Ok(files) => Ok((files, true)),
                Err(_) => self
                    .old
                    .copy(backup, &publish)
                    .and_then(|_| activate(self.old))
                    .map(|files| (files, false)),
            },
            Err(_) => {
                // No live file or registered value was touched.
                if owns_backup {
                    clear_backup(backup);
                }
                unoccupied(dir)?;
                if !quiet() {
                    return Err(Failure::Busy);
                }
                let _files = self.old.verify(dir, self.registry, self.highest)?;
                return Ok(if restart().is_ok() {
                    Outcome::Restored
                } else {
                    Outcome::RestoredLaunchFailed
                });
            }
        };
        let Ok((_files, updated)) = installed else {
            // A failed restore must not expose a mixed GUI or consume the backup.
            let _ = fs::remove_file(dir.join(GUI));
            return Ok(Outcome::Repair);
        };
        clear_backup(backup);
        // Keep the verified handles until launch. A new endpoint appearing
        // during publication must not redirect the restarted desktop.
        Ok(match (updated, quiet() && restart().is_ok()) {
            (true, true) => Outcome::Updated,
            (false, true) => Outcome::Restored,
            (true, false) => Outcome::LaunchFailed,
            (false, false) => Outcome::RestoredLaunchFailed,
        })
    }
}

fn clear_backup(backup: &Path) {
    let publish = backup.join("publish");
    for name in FILES {
        let _ = fs::remove_file(publish.join(name));
        let _ = fs::remove_file(backup.join(name));
    }
    let _ = fs::remove_file(backup.join(RECORD));
    let _ = fs::remove_dir(publish);
    let _ = fs::remove_dir(backup);
}
