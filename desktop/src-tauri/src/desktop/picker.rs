use std::path::Path;

use windows::Win32::Foundation::{E_INVALIDARG, ERROR_CANCELLED, HWND};
use windows::Win32::System::Com::{
    CLSCTX_INPROC_SERVER, COINIT_APARTMENTTHREADED, COINIT_DISABLE_OLE1DDE, CoCreateInstance,
    CoInitializeEx, CoTaskMemFree, CoUninitialize,
};
use windows::Win32::UI::Shell::{
    FOS_ALLOWMULTISELECT, FOS_DONTADDTORECENT, FOS_FORCEFILESYSTEM, FOS_NOCHANGEDIR,
    FOS_PATHMUSTEXIST, FOS_PICKFOLDERS, FileOpenDialog, IFileOpenDialog, SIGDN_FILESYSPATH,
};
use windows::core::Result;

struct Apartment;

impl Drop for Apartment {
    fn drop(&mut self) {
        // Paired with successful initialization on this blocking thread, including S_FALSE.
        unsafe { CoUninitialize() }
    }
}

pub(super) fn show(owner: HWND) -> Result<Option<String>> {
    // All COM objects stay on this thread and drop before the apartment.
    let path = unsafe {
        CoInitializeEx(None, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE).ok()?;
        let _apartment = Apartment;
        let dialog: IFileOpenDialog =
            CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER)?;
        dialog.SetOptions(
            (dialog.GetOptions()? & !FOS_ALLOWMULTISELECT)
                | FOS_PICKFOLDERS
                | FOS_FORCEFILESYSTEM
                | FOS_PATHMUSTEXIST
                | FOS_NOCHANGEDIR
                | FOS_DONTADDTORECENT,
        )?;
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
    // The shared workspace entry trims input. Never silently open a different directory.
    let directory = Path::new(&path);
    if path.trim() != path || !directory.is_absolute() || !directory.is_dir() {
        return Err(E_INVALIDARG.into());
    }
    Ok(Some(path))
}
