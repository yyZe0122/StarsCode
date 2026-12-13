fn main() {
    #[cfg(windows)]
    {
        let manifest = tauri_build::AppManifest::new().commands(&[
            "connection_state",
            "list_roots",
            "root_view",
            "root_history",
            "subscribe_open",
            "subscribe_applied",
            "unsubscribe",
            "start_turn",
            "cancel_run",
            "get_interaction",
            "answer_approval",
            "answer_question",
            "prepare_handoff",
            "get_turn_handoff",
        ]);
        tauri_build::try_build(tauri_build::Attributes::new().app_manifest(manifest))
            .expect("failed to build StarsCode desktop resources");
    }
}
