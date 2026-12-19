# Live-view clips

Recording requires both live view and motion. An applied snapshot controls recording through
`features.clips`. Without a snapshot, only dev and self-test enable it. Hot-folder and
digiCamControl captures have no motion. EDSDK live view will feed the same recorder.

One camera enumeration feeds a latest-frame preview and any active recording windows.
The shutter trigger starts a five-second window after the countdown. Each 50 ms interval
accepts its first timestamped frame. Late frames never fill earlier slots. Leaving Capture
ends the window early, including on the way to Review. A burst with fewer than two
decodable JPEGs is logged and skipped.

After ingest, the booth resolves the photo hash to its database ID. Background work writes
`clips/<session>/<photoId>/0001.jpg` through at most `0100.jpg` before recording the row
with the still's capture time. The renderer handles one row per pass, also accepting legacy
Go sequences starting at zero. It publishes `clip.gif` in the same directory at up to 720 px
on the long edge, 20 fps, using the Go-derived 255-colour palette plus transparency.
Failed renders back off for a minute so other clips can proceed.

Delivery saves the clip choice on each selected derivative's local upload payload before
scanning for rendered GIFs. A later render commits its path, time and matching upload
together, including after a restart or photo acknowledgement. The outbox uses kind
`upload` with payload kind `clip` and a root-relative path. Dev and self-test rows are
marked `local_only` and cannot be sent by the worker. Production delivery requires
digital delivery to be enabled. The seven-day sweep can remove expired source frames
while a pending upload protects its GIF. The clip row remains after purge.
