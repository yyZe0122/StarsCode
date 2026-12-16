use std::path::{Component, Path, Prefix};

use windows::Win32::Foundation::{E_INVALIDARG, ERROR_CANCELLED, HWND};
use windows::Win32::System::Com::{
    CLSCTX_INPROC_SERVER, COINIT_APARTMENTTHREADED, COINIT_DISABLE_OLE1DDE, CoCreateInstance,
    CoInitializeEx, CoTaskMemFree, CoUninitialize,
};
use windows::Win32::UI::Shell::{
    Common::COMDLG_FILTERSPEC, FOS_ALLOWMULTISELECT, FOS_DONTADDTORECENT, FOS_FILEMUSTEXIST,
    FOS_FORCEFILESYSTEM, FOS_NOCHANGEDIR, FOS_NODEREFERENCELINKS, FOS_NOTESTFILECREATE,
    FOS_OVERWRITEPROMPT, FOS_PATHMUSTEXIST, FOS_PICKFOLDERS, FOS_STRICTFILETYPES, FileOpenDialog,
    FileSaveDialog, IFileDialog, IFileOpenDialog, IFileSaveDialog, PathIsNetworkPathW,
    SIGDN_FILESYSPATH,
};
use windows::core::{HSTRING, Result, w};

#[derive(Clone, Copy, PartialEq, Eq)]
pub(super) enum Kind {
    Workspace,
    Program,
    AcpArgument,
    ImageExport,
}

struct Apartment;

impl Drop for Apartment {
    fn drop(&mut self) {
        // Paired with successful initialization on this blocking thread, including S_FALSE.
        unsafe { CoUninitialize() }
    }
}

pub(super) fn show(owner: HWND, kind: Kind) -> Result<Option<String>> {
    // All COM objects stay on this thread and drop before the apartment.
    let selected = unsafe {
        CoInitializeEx(None, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE).ok()?;
        let _apartment = Apartment;
        let open: IFileOpenDialog;
        let save: IFileSaveDialog;
        let dialog: &IFileDialog = if kind == Kind::ImageExport {
            save = CoCreateInstance(&FileSaveDialog, None, CLSCTX_INPROC_SERVER)?;
            &save
        } else {
            open = CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER)?;
            &open
        };
        let mut options = (dialog.GetOptions()? & !FOS_ALLOWMULTISELECT)
            | FOS_FORCEFILESYSTEM
            | FOS_PATHMUSTEXIST
            | FOS_NOCHANGEDIR
            | FOS_DONTADDTORECENT;
        match kind {
            Kind::Workspace => options |= FOS_PICKFOLDERS,
            Kind::Program | Kind::AcpArgument => {
                options |= FOS_FILEMUSTEXIST | FOS_NODEREFERENCELINKS;
                if kind == Kind::Program {
                    dialog.SetFileTypes(&[COMDLG_FILTERSPEC {
                        pszName: w!("EXE (*.exe)"),
                        pszSpec: w!("*.exe"),
                    }])?;
                }
            }
            Kind::ImageExport => {
                // The dialog only proposes a destination. Even a test file
                // or an overwrite prompt would precede the user's confirmation.
                options &= !(FOS_OVERWRITEPROMPT | FOS_FILEMUSTEXIST);
                options |= FOS_NOTESTFILECREATE | FOS_NODEREFERENCELINKS | FOS_STRICTFILETYPES;
                dialog.SetFileTypes(&[COMDLG_FILTERSPEC {
                    pszName: w!("WebP (*.webp)"),
                    pszSpec: w!("*.webp"),
                }])?;
                dialog.SetDefaultExtension(w!("webp"))?;
                let now = time::OffsetDateTime::now_utc().unix_timestamp();
                dialog.SetFileName(&HSTRING::from(format!("starscode-{now}.webp")))?;
            }
        }
        dialog.SetOptions(options)?;
        if let Err(error) = dialog.Show(Some(owner)) {
            if error.code() == ERROR_CANCELLED.to_hresult() {
                return Ok(None);
            }
            return Err(error);
        }
        let name = dialog.GetResult()?.GetDisplayName(SIGDN_FILESYSPATH)?;
        let path = name.to_string();
        CoTaskMemFree(Some(name.0.cast()));
        path?
    };
    let path = Path::new(&selected);
    if !path.is_absolute() {
        return Err(E_INVALIDARG.into());
    }
    if kind != Kind::Workspace
        && path.components().any(|part| match part {
            Component::ParentDir => true,
            Component::Normal(name) => name.as_encoded_bytes().contains(&b':'),
            _ => false,
        })
    {
        return Err(E_INVALIDARG.into());
    }
    let valid = match kind {
        // The shared workspace entry trims input. Never silently open a different directory.
        Kind::Workspace => selected.trim() == selected && path.is_dir(),
        Kind::Program => {
            local_program(path)
                && path.is_file()
                && path
                    .canonicalize()
                    .is_ok_and(|target| local_program(&target))
        }
        Kind::AcpArgument => path.is_file(),
        Kind::ImageExport => {
            path.extension()
                .is_some_and(|ext| ext.eq_ignore_ascii_case("webp"))
                && path.parent().is_some_and(Path::is_dir)
                && matches!(path.symlink_metadata(), Err(e) if e.kind() == std::io::ErrorKind::NotFound)
        }
    };
    if !valid {
        return Err(E_INVALIDARG.into());
    }
    Ok(Some(selected))
}

fn local_program(path: &Path) -> bool {
    let Some(Component::Prefix(prefix)) = path.components().next() else {
        return false;
    };
    // A mapped drive can have an ordinary drive letter. Check the short
    // root even for long paths and verbatim paths returned by canonicalize.
    let (Prefix::Disk(letter) | Prefix::VerbatimDisk(letter)) = prefix.kind() else {
        return false;
    };
    let root = HSTRING::from(format!("{}:\\", char::from(letter)));
    let network = unsafe { PathIsNetworkPathW(&root) };
    path.extension()
        .is_some_and(|ext| ext.eq_ignore_ascii_case("exe"))
        && !network.as_bool()
}
