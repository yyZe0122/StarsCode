use std::{fmt, str::FromStr};

use base64::prelude::{BASE64_STANDARD, Engine as _};
use serde::{Deserialize, Deserializer, Serialize, Serializer, de};

use super::{
    BridgeError, BridgeResult, CoreId, ProfileId, StartTurnParams, WorkspaceKey,
    deserialize_object, is_lower_hex, present, profiles::profile_object,
    validate_profile_workspace,
};

const MAX_IMAGE: usize = 512 << 10;
const MAX_INPUT_IMAGE: usize = 10 << 20;
const MAX_VIDEO: usize = 8 << 20;
const UPLOAD_CHUNK: usize = 256 << 10;
const MAX_CHUNK: usize = 65536;

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum ImageMime {
        Png => "image/png",
        Jpeg => "image/jpeg",
        Webp => "image/webp",
    }
);

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum MediaMime {
        Png => "image/png",
        Jpeg => "image/jpeg",
        Webp => "image/webp",
        Mp4 => "video/mp4",
        Webm => "video/webm",
    }
);

impl MediaMime {
    fn image(self) -> Option<ImageMime> {
        match self {
            Self::Png => Some(ImageMime::Png),
            Self::Jpeg => Some(ImageMime::Jpeg),
            Self::Webp => Some(ImageMime::Webp),
            Self::Mp4 | Self::Webm => None,
        }
    }

    pub(crate) fn video(self) -> bool {
        matches!(self, Self::Mp4 | Self::Webm)
    }

    fn valid_size(self, bytes: usize) -> bool {
        if self.video() {
            (1..=MAX_VIDEO).contains(&bytes)
        } else {
            (1..=MAX_INPUT_IMAGE).contains(&bytes)
        }
    }

    pub(crate) fn valid_metadata(self, bytes: usize, duration_ms: Option<usize>) -> bool {
        self.valid_size(bytes)
            && if self.video() {
                matches!(duration_ms, Some(1..=60000))
            } else {
                duration_ms.is_none()
            }
    }
}

wire_enum!(
    #[derive(Clone, Copy, PartialEq, Eq, Serialize)]
    pub enum MediaState {
        Staged => "staged",
        Bound => "bound",
    }
);

fn digest(value: &str) -> bool {
    is_lower_hex(value, 64)
}

id_type!(MediaDigest, digest, "invalid media digest");

// Accept only an unescaped JSON string with canonical standard padding and
// trailing bits. Bound the encoded form before allocating the byte buffer.
#[derive(Clone)]
pub struct MediaData<const LIMIT: usize = MAX_IMAGE>(Vec<u8>);

impl<'de, const LIMIT: usize> Deserialize<'de> for MediaData<LIMIT> {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let encoded = <&str>::deserialize(deserializer)?;
        let invalid = || <D::Error as de::Error>::custom("invalid media data");
        if encoded.len() > LIMIT.div_ceil(3) * 4 {
            return Err(invalid());
        }
        let data = BASE64_STANDARD.decode(encoded).map_err(|_| invalid())?;
        if data.len() > LIMIT {
            return Err(invalid());
        }
        Ok(Self(data))
    }
}

impl<const LIMIT: usize> Serialize for MediaData<LIMIT> {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(&BASE64_STANDARD.encode(&self.0))
    }
}

// Like template writes, these objects reject positional arrays, duplicate
// fields, unknown keys and explicit nulls, and redact their Debug output.
profile_object!(MediaUploadParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    mime: ImageMime,
    data_b64: MediaData,
});

profile_object!(MediaUploadResult {
    media_id: CoreId,
    mime: ImageMime,
    bytes: usize,
    sha256: MediaDigest,
});

impl MediaUploadParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        let data = &self.data_b64.0;
        let valid = match self.mime {
            ImageMime::Png => data.starts_with(b"\x89PNG\r\n\x1a\n"),
            ImageMime::Jpeg => data.starts_with(b"\xff\xd8\xff"),
            ImageMime::Webp => {
                data.starts_with(b"RIFF") && data.len() >= 12 && &data[8..12] == b"WEBP"
            }
        };
        if !valid {
            return Err(BridgeError::invalid("image signature mismatch"));
        }
        Ok(())
    }

    #[cfg(windows)]
    pub(crate) fn matches(&self, result: &MediaUploadResult) -> bool {
        use sha2::{Digest, Sha256};
        self.mime == result.mime
            && self.data_b64.0.len() == result.bytes
            && result.sha256.as_str() == super::lower_hex(&Sha256::digest(&self.data_b64.0))
    }
}

profile_object!(MediaUploadBeginParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    mime: MediaMime,
    bytes: usize,
    sha256: MediaDigest,
});

profile_object!(MediaUploadBeginResult {
    upload_id: CoreId,
    next_offset: usize,
});

profile_object!(MediaUploadChunkParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    upload_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    mime: Option<ImageMime>,
    offset: usize,
    data_b64: MediaData<UPLOAD_CHUNK>,
});

profile_object!(MediaUploadChunkResult { next_offset: usize });

profile_object!(MediaUploadCommitParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    upload_id: CoreId,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    mime: Option<ImageMime>,
});

profile_object!(MediaUploadCommitResult {
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    upload_id: Option<CoreId>,
    media_id: CoreId,
    mime: MediaMime,
    bytes: usize,
    sha256: MediaDigest,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    duration_ms: Option<usize>,
});

impl MediaUploadBeginParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        if !self.mime.valid_size(self.bytes) {
            return Err(BridgeError::invalid("invalid upload size"));
        }
        Ok(())
    }
}

impl MediaUploadChunkParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        // Core knows which chunk is the tail and the current upload position.
        let limit = if self.mime.is_some() { MAX_INPUT_IMAGE } else { MAX_VIDEO };
        if self.offset >= limit
            || self.data_b64.0.len() > limit - self.offset
            || self.data_b64.0.is_empty()
        {
            return Err(BridgeError::invalid("invalid upload chunk"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, result: &MediaUploadChunkResult) -> bool {
        self.offset.checked_add(self.data_b64.0.len()) == Some(result.next_offset)
    }
}

impl MediaUploadChunkResult {
    pub(crate) fn valid(&self) -> bool {
        (1..=MAX_INPUT_IMAGE.max(MAX_VIDEO)).contains(&self.next_offset)
    }
}

impl MediaUploadCommitResult {
    pub(crate) fn valid(&self) -> bool {
        self.mime.valid_metadata(self.bytes, self.duration_ms)
            && self.mime.video() == self.upload_id.is_none()
            && self.upload_id.as_ref() != Some(&self.media_id)
    }
}

impl MediaUploadCommitParams {
    pub(crate) fn matches(&self, result: &MediaUploadCommitResult) -> bool {
        self.upload_id != result.media_id
            && self.mime == result.mime.image()
            && result.upload_id.as_ref() == self.mime.map(|_| &self.upload_id)
    }
}

profile_object!(MediaStatParams {
    workspace: String,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    media_id: CoreId,
});

profile_object!(MediaStatResult {
    workspace_key: WorkspaceKey,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    tree_id: Option<CoreId>,
    state: MediaState,
    media_id: CoreId,
    mime: MediaMime,
    bytes: usize,
    sha256: MediaDigest,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    duration_ms: Option<usize>,
});

impl MediaStatParams {
    pub(crate) fn matches(&self, result: &MediaStatResult) -> bool {
        self.media_id == result.media_id
            && (self.tree_id == result.tree_id
                || result.state == MediaState::Staged && result.tree_id.is_none())
    }
}

pub(crate) fn image_size(bytes: usize) -> bool {
    (1..=MAX_IMAGE).contains(&bytes)
}

profile_object!(MediaRef {
    workspace_key: WorkspaceKey,
    tree_id: CoreId,
    media_id: CoreId,
    mime: MediaMime,
    bytes: usize,
    sha256: MediaDigest,
    #[serde(default, deserialize_with = "present", skip_serializing_if = "Option::is_none")]
    duration_ms: Option<usize>,
});

impl MediaRef {
    pub(super) fn valid_for(&self, tree: &CoreId) -> bool {
        &self.tree_id == tree
            && self.mime.valid_metadata(self.bytes, self.duration_ms)
            && (self.mime.video() || image_size(self.bytes))
    }
}

profile_object!(MediaReadParams {
    workspace: String,
    tree_id: CoreId,
    media_id: CoreId,
    offset: usize,
    length: usize,
});

profile_object!(MediaReadResult {
    media_id: CoreId,
    mime: MediaMime,
    bytes: usize,
    sha256: MediaDigest,
    offset: usize,
    next_offset: usize,
    eof: bool,
    data_b64: MediaData<MAX_CHUNK>,
});

impl MediaReadParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        if self.offset > MAX_INPUT_IMAGE.max(MAX_VIDEO) || !(1..=MAX_CHUNK).contains(&self.length) {
            return Err(BridgeError::invalid("invalid media range"));
        }
        Ok(())
    }

    pub(crate) fn matches(&self, result: &MediaReadResult) -> bool {
        self.media_id == result.media_id
            && self.offset == result.offset
            && result.next_offset == result.bytes.min(self.offset + self.length)
    }
}

impl MediaReadResult {
    pub(crate) fn valid(&self) -> bool {
        self.mime.valid_size(self.bytes)
            && self.next_offset <= self.bytes
            && self.eof == (self.next_offset == self.bytes)
            && (self.eof || self.next_offset > self.offset)
            && self.next_offset.checked_sub(self.offset) == Some(self.data_b64.0.len())
    }
}

profile_object!(MediaExportParams {
    workspace: String,
    tree_id: CoreId,
    media_id: CoreId,
    relative_path: String,
});

profile_object!(MediaExportResult {
    media_id: CoreId,
    bytes: usize,
    sha256: MediaDigest,
});

impl MediaExportParams {
    pub(crate) fn validate(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        // The Core verifies filesystem identity, links and exclusive creation.
        let path = &self.relative_path;
        if path.trim().is_empty()
            || path.contains(['\0', ':'])
            || path.split(['/', '\\']).any(|part| {
                matches!(part, "" | "." | "..")
                    || part.eq_ignore_ascii_case(".git")
                    || part.eq_ignore_ascii_case(".starscode")
            })
        {
            return Err(BridgeError::invalid("invalid export path"));
        }
        Ok(())
    }
}

profile_object!(MediaAttachment { media_id: CoreId });

profile_object!(SeedAttachment {
    port_id: ProfileId,
    media_id: CoreId,
});

impl StartTurnParams {
    pub(super) fn validate_media_turn(&self) -> BridgeResult<()> {
        validate_profile_workspace(Some(&self.workspace), None)?;
        if let Some(items) = &self.attachments {
            let mut seen = std::collections::HashSet::new();
            if !(1..=64).contains(&items.len()) || items.iter().any(|a| !seen.insert(&a.media_id)) {
                return Err(BridgeError::invalid("invalid media attachments"));
            }
        }
        let selection = |s: &str| !s.is_empty() && s.trim() == s;
        if self.handoff.as_ref().is_some_and(|h| {
            self.attachments.is_some()
                || self.session_id.is_none()
                || self.driver.is_none()
                || self.model.is_none()
                || self.role.is_some()
                || h.base_seq == super::Sequence::ZERO
                || !super::valid_handoff_body(&h.body)
                || !digest(&h.confirmation_sha256)
        }) || self.input.len() > crate::wire::MAX_PAYLOAD
            // Text turns may also replay video or authorize a drawing tool.
            || !matches!(
                self.driver.as_deref(),
                None | Some("native" | "codex" | "claude" | "acp" | "antigravity")
            )
            || self.driver.as_deref() == Some("antigravity") && self.attachments.is_some()
            || !matches!(self.mode.as_deref(), None | Some("agent" | "plan"))
            || self.provider.as_deref().is_some_and(|s| !selection(s))
            || self.model.as_ref().is_some_and(|s| {
                !s.split_once('/').is_some_and(|(provider, model)| {
                    selection(provider)
                        && selection(model)
                        && self.provider.as_deref().is_none_or(|p| p == provider)
                })
            })
        {
            return Err(BridgeError::invalid("invalid media turn"));
        }
        Ok(())
    }
}
