// FORWARDABLE_TYPES: what a viewer socket may say to the agent. The same set
// as the Go relay's forwardableTypes (internal/relay/server.go), held to it by
// TestTheHostedRelayForwardsTheSameTypes: a type added to one is added to the
// other, or that test fails.
//
// Everything else a viewer sends goes no further. The room checks no PIN, so
// a viewer socket is anyone who knows the session id; the relay's own
// messages ("error", "connected", "closed", ...) must reach the agent only
// from the relay.
export const FORWARDABLE_TYPES: ReadonlySet<string> = new Set([
  "data", "resize", "resume", "term_link", "term_ack",
  "snapshot_part", "snapshot_ack",
  "kex_init", "kex_resp",
  "pake_init", "pake_resp", "pake_busy",
  "sealed",
  "own_init", "own_resp", "own_busy",
  "dir_query", "dir_resp", "dir_rename",
  "dir_revoke_self", "dir_kill", "dir_sleep", "dir_integrate", "dir_folders",
  "window_list", "window_ctl",
  "window_frame", "window_input", "window_ack",
  "window_close",
  "app_list", "app_open",
  "host_info", "new_session",
  "notify", "download",
  "speech", "speech_in", "turn_text",
  "secret_ask", "secret_seen", "secret_answer", "secret_done",
  "window_notes", "window_note_act",
  "upload", "upload_ack",
  "changelog", "upgrade", "switch_channel",
  "helper_act", "helper_install",
  "webrtc_hello", "webrtc_offer",
  "webrtc_answer", "webrtc_ice",
]);
