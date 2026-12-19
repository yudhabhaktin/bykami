# Tethered cameras without an SDK

Create a writable JPEG destination and point the tethering tool at the same
folder as **Folder masuk** (default `hot` under **Folder data**). Use one tool
per camera. Neither fallback supplies live view or motion clips.

| Camera driver | Model | Shutter |
| --- | --- | --- |
| `hotfolder` | Camera (hot folder) | After the countdown, “Tekan tombol kamera sekarang” asks the person to press the shutter. EOS Utility can transfer the JPEG. |
| `digicamcontrol` | digiCamControl by default | Enable the digiCamControl HTTP service. The booth sends one GET after the countdown and shows “Foto akan muncul otomatis setelah diambil.” |

The optional digiCamControl binding settings are `model` and `url`. The App
reads them from `DigiCamControlModel` and `DigiCamControlUrl` in `device.json`.
The URL defaults to `http://127.0.0.1:5513/?slc=capturenoaf` and requires HTTP
or HTTPS with a host. Discovery and health checks only connect to the TCP
port (2 s). The GET has a 10 s timeout. Any 2xx starts the wait, even if
the tool reports an error in the body. Redirects and other statuses fail.

In **Teknisi**, tap **Kamera** to cycle through discovered drivers, then
restart. **Doctor** refreshes discovery after starting digiCamControl.
Development defaults to `sim-camera` and skips HTTP service discovery on
startup unless explicitly configured for digiCamControl. Production excludes
the simulator. **Otomatis** clears the local `Camera` override, so cloud
`desired_drivers.camera` wins, followed by a single discovered driver.
The hot folder always appears, even if missing. If both drivers appear
without a preference, the booth reports Missing and blocks capture.
Choose one explicitly. An unavailable requested driver cannot silently
switch to another. Folder health checks use a temporary non-JPEG file.

Both drivers return `Waiting`. Ingest must land a new photo attributed to
the open session within 60 s. The first such photo counts regardless of
filename, so keep unrelated files out of the folder. A timeout follows
the capture failure path. `Accepted` still requires the expected filename
within 15 s. Both paths use the existing ingest and derivative pipeline.

The private Canon EDSDK driver will handle USB shutter control, live view
and JPEG transfer directly, replacing the external tethering tool while
keeping the same ingest path.
