use std::collections::HashSet;
use std::ptr::null_mut;

use base64::prelude::{BASE64_STANDARD, Engine as _};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use time::{OffsetDateTime, format_description::well_known::Rfc3339};
use windows_sys::Win32::Security::Cryptography::{
    BCRYPT_PAD_PSS, BCRYPT_PSS_PADDING_INFO, BCRYPT_RSA_ALG_HANDLE, BCRYPT_RSAPUBLIC_BLOB,
    BCRYPT_RSAPUBLIC_MAGIC, BCRYPT_SHA256_ALGORITHM, BCryptDestroyKey, BCryptImportKeyPair,
    BCryptVerifySignature,
};

use super::{Failure, Language, Result, hex};

pub(super) const METADATA_LIMIT: usize = 1 << 20;
const MANIFEST_LIMIT: u64 = 16 << 10;
const INSTALLER_LIMIT: u64 = 256 << 20;
const SIGNATURE_SIZE: usize = 384;
pub(super) type Modulus = [u8; SIGNATURE_SIZE];
pub(super) type Version = [u64; 3];

pub(super) fn installer_name(version: &str) -> String {
    format!("StarsCode-Desktop-{version}-Windows-x64-Setup.exe")
}

pub(super) fn version(input: &str) -> Option<Version> {
    let mut parts = input.split('.');
    let mut version = [0; 3];
    for part in &mut version {
        let text = parts.next()?;
        if !text.bytes().all(|c| c.is_ascii_digit()) || (text.len() > 1 && text.starts_with('0')) {
            return None;
        }
        *part = text.parse().ok()?;
    }
    parts.next().is_none().then_some(version)
}

pub(super) fn modulus(encoded: &str) -> Option<Modulus> {
    if encoded.len() != 512 {
        return None;
    }
    let key: Modulus = BASE64_STANDARD.decode(encoded).ok()?.try_into().ok()?;
    (key[0] & 0x80 != 0 && key[SIGNATURE_SIZE - 1] & 1 != 0).then_some(key)
}

pub(super) fn digest(bytes: &[u8]) -> String {
    hex(&Sha256::digest(bytes))
}

pub(super) fn valid_digest(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|c| c.is_ascii_digit() || (b'a'..=b'f').contains(&c))
}

// GitHub includes many other fields (including URLs). None of them can select
// a download host, a local filename or a key.
#[derive(Debug, Deserialize, Serialize, PartialEq, Eq)]
pub(super) struct Asset {
    pub id: u64,
    pub name: String,
    state: String,
    pub size: u64,
    digest: String,
}

impl Asset {
    pub fn sha256(&self) -> &str {
        &self.digest["sha256:".len()..]
    }

    pub fn check(&self, bytes: &[u8]) -> bool {
        self.size == bytes.len() as u64 && self.sha256() == digest(bytes)
    }
}

#[derive(Debug, Deserialize, Serialize, PartialEq, Eq)]
pub(super) struct Release {
    id: u64,
    tag_name: String,
    draft: bool,
    prerelease: bool,
    published_at: String,
    body: String,
    assets: Vec<Asset>,
}

impl Release {
    // Only a newer release needs the signed nine-file layout. In particular,
    // don't report a missing signature on the last manually installed version.
    pub fn parse(bytes: &[u8], current: Version, highest: Option<Version>) -> Result<Option<Self>> {
        if bytes.len() > METADATA_LIMIT {
            return Err(Failure::Package);
        }
        let mut release: Self = serde_json::from_slice(bytes).map_err(|_| Failure::Package)?;
        let latest = release
            .tag_name
            .strip_prefix('v')
            .and_then(version)
            .ok_or(Failure::Changed)?;
        if release.id == 0
            || release.draft
            || release.prerelease
            || OffsetDateTime::parse(&release.published_at, &Rfc3339).is_err()
        {
            return Err(Failure::Changed);
        }
        if highest.is_some_and(|floor| latest < floor) {
            return Err(Failure::Changed);
        }
        if latest <= current {
            return Ok(None);
        }

        release.body = release
            .body
            .replace("\r\n", "\n")
            .trim_end_matches('\n')
            .to_owned();
        if !release
            .body
            .starts_with(&format!("# StarsCode {}\n", release.tag_name))
        {
            return Err(Failure::Signature);
        }
        let v = release.latest();
        let installer = installer_name(v);
        let signature = format!("{installer}.sig");
        let mut names = HashSet::from([
            installer.clone(),
            signature.clone(),
            "checksums.txt".to_owned(),
        ]);
        for suffix in [
            "Linux-ARM64.tar.gz",
            "Linux-x64.tar.gz",
            "Windows-ARM64.zip",
            "Windows-x64.zip",
            "macOS-AppleSilicon.tar.gz",
            "macOS-Intel.tar.gz",
        ] {
            names.insert(format!("StarsCode-CLI-{v}-{suffix}"));
        }
        let mut ids = HashSet::new();
        for asset in &release.assets {
            if asset.name == signature && asset.size != SIGNATURE_SIZE as u64 {
                return Err(Failure::Signature);
            }
            if asset.id == 0
                || !ids.insert(asset.id)
                || !names.remove(&asset.name)
                || asset.state != "uploaded"
                || asset.size == 0
                || !asset
                    .digest
                    .strip_prefix("sha256:")
                    .is_some_and(valid_digest)
                || (asset.name == installer && asset.size > INSTALLER_LIMIT)
                || (asset.name == "checksums.txt" && asset.size > MANIFEST_LIMIT)
            {
                return Err(Failure::Package);
            }
        }
        if names.contains(&signature) {
            return Err(Failure::Signature);
        }
        if !names.is_empty() {
            return Err(Failure::Package);
        }
        // Same order as the published seven-entry GoReleaser checksum list.
        release.assets.sort_unstable_by(|a, b| a.name.cmp(&b.name));
        Ok(Some(release))
    }

    pub fn latest(&self) -> &str {
        &self.tag_name[1..]
    }

    fn asset(&self, suffix: &str) -> &Asset {
        self.assets
            .iter()
            .find(|a| a.name.ends_with(suffix))
            .unwrap()
    }

    pub fn installer(&self) -> &Asset {
        self.asset(".exe")
    }

    pub fn signature(&self) -> &Asset {
        self.asset(".sig")
    }

    pub fn checksums(&self) -> &Asset {
        self.asset("checksums.txt")
    }

    pub fn check_manifest(&self, bytes: &[u8]) -> Result<()> {
        let mut expected = String::new();
        for asset in &self.assets {
            if asset.name != "checksums.txt" && !asset.name.ends_with(".sig") {
                expected.push_str(&format!("{}  {}\n", asset.sha256(), asset.name));
            }
        }
        if !self.checksums().check(bytes) || bytes != expected.as_bytes() {
            return Err(Failure::Package);
        }
        Ok(())
    }

    fn message(&self) -> String {
        let file = self.installer();
        format!(
            "StarsCode/desktop-update/v1\nyyZe0122/StarsCode\nstable\nwindows-amd64\n{}\n{}\n{}\n{}\n{}\n",
            self.tag_name,
            file.name,
            file.size,
            file.sha256(),
            digest(self.body.as_bytes())
        )
    }

    pub fn fingerprint(&self) -> String {
        digest(self.message().as_bytes())
    }

    pub fn verify(&self, key: &Modulus, signature: &[u8]) -> Result<()> {
        let hash = Sha256::digest(self.message().as_bytes());
        if !self.signature().check(signature) || !verify_pss(key, &hash, signature) {
            return Err(Failure::Signature);
        }
        Ok(())
    }

    pub fn summary(&self, language: Language) -> String {
        summary(&self.body, language)
    }
}

fn verify_pss(modulus: &Modulus, hash: &[u8], signature: &[u8]) -> bool {
    if signature.len() != SIGNATURE_SIZE {
        return false;
    }
    // BCRYPT_RSAKEY_BLOB has six little-endian DWORDs, followed by the
    // big-endian exponent 65537 and the unsigned big-endian modulus.
    let mut blob = Vec::new();
    for word in [BCRYPT_RSAPUBLIC_MAGIC, 3072, 3, 384, 0, 0] {
        blob.extend_from_slice(&word.to_le_bytes());
    }
    blob.extend_from_slice(&[1, 0, 1]);
    blob.extend_from_slice(modulus);
    let mut key = null_mut();
    // Windows 10+ provides a non-owning pseudo-handle for the RSA provider.
    if unsafe {
        BCryptImportKeyPair(
            BCRYPT_RSA_ALG_HANDLE,
            null_mut(),
            BCRYPT_RSAPUBLIC_BLOB,
            &mut key,
            blob.as_ptr(),
            blob.len() as u32,
            0,
        )
    } != 0
    {
        return false;
    }
    let padding = BCRYPT_PSS_PADDING_INFO {
        pszAlgId: BCRYPT_SHA256_ALGORITHM,
        cbSalt: 32,
    };
    unsafe {
        let status = BCryptVerifySignature(
            key,
            (&padding as *const BCRYPT_PSS_PADDING_INFO).cast(),
            hash.as_ptr(),
            hash.len() as u32,
            signature.as_ptr(),
            signature.len() as u32,
            BCRYPT_PAD_PSS,
        );
        BCryptDestroyKey(key);
        status == 0
    }
}

fn summary(body: &str, language: Language) -> String {
    let headings = match language {
        Language::Zh => ["## 主要变化", "## Highlights"],
        Language::En => ["## Highlights", "## 主要变化"],
    };
    let lines = || body.lines().map(str::trim);
    for heading in headings {
        let mut section = lines()
            .skip_while(|line| *line != heading)
            .skip(1)
            .take_while(|line| !line.starts_with("## ") && !line.starts_with("# "));
        let result = excerpt(section.clone().filter(|line| {
            ["- ", "* ", "+ "]
                .iter()
                .any(|prefix| line.starts_with(prefix))
        }));
        if !result.is_empty() {
            return result;
        }
        let result = excerpt(&mut section);
        if !result.is_empty() {
            return result;
        }
    }
    excerpt(lines())
}

fn excerpt<'a>(lines: impl Iterator<Item = &'a str>) -> String {
    lines
        .filter_map(plain_line)
        .take(3)
        .collect::<Vec<_>>()
        .join("\n")
        .chars()
        .take(480)
        .collect()
}

fn plain_line(line: &str) -> Option<String> {
    // Check the final text, since removing markup and bidirectional
    // overrides can join pieces of a URL that looked harmless separately.
    let plain: String = line
        .trim_start_matches(['-', '*', '+', ' '])
        .chars()
        .filter(|c| {
            !c.is_control()
                && !matches!(c,
            '*' | '~' | '\u{60}' | '\u{061c}' | '\u{200b}'..='\u{200f}' |
            '\u{2028}'..='\u{202e}' | '\u{2066}'..='\u{2069}' | '\u{feff}')
        })
        .take(480)
        .collect();
    let text = plain.trim();
    let lower = text.to_ascii_lowercase();
    if text.is_empty()
        || text.starts_with(['#', '>', '|', '/'])
        || text.contains(['<', '>', '[', ']', '\\'])
        || [
            "//",
            "www.",
            ":/",
            "javascript:",
            "mailto:",
            "file:",
            "data:",
        ]
        .iter()
        .any(|p| lower.contains(p))
    {
        return None;
    }
    Some(text.to_owned())
}
