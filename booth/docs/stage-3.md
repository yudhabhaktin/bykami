# Simulator bench

Use an empty, dedicated directory on Windows. The simulator ingests image files from its inbox. Keep this separate from any existing library.

```powershell
dotnet run -c Release --project booth/src/Bykami.Booth.App -- --dev --root "$env:LOCALAPPDATA/BykamiBench"
```

The yellow banner stays on for the entire dev run. A fresh dev database starts with one 700-sheet roll. The simulated printer runs at 10× and copies submitted sheets to `sim-prints`. A submission file is evidence of spooling. The ledger records consumption on completion only. The extra sheet uses a bench price of Rp 15.000 pending cloud configuration. Without `--dev`, neither simulated devices nor the payment provider are opened. Run `--self-test` with a separate empty root for the headless simulator gate.

## Operator

Before exposing the booth to customers, hold the upper-right corner for three seconds or press Ctrl+Shift+F12. On first access set and confirm a local technician PIN of 6–12 digits. Sign in and select **PIN staf** to provision staff. There is no default PIN. Five failed logins lock both roles for five minutes. Inactivity returns the operator panel to the booth after two minutes.

The launch root anchors `device.json`, `operator.log` and the local `export.log`. The data directory resolves against that root and the inbox resolves against the data directory. Changing folders selects new storage on restart and does not migrate old data. Enter paths with a technician keyboard. Save folder edits before using another setting. Restart from the operator screen between sessions to apply bindings, folders, stall simulation, rotation or scale.

- During a countdown sign in as technician, select **Simulasikan kamera terputus**, then return. The camera message replaces the count. Repeat with **Sambungkan kamera** to resume.
- Enable **Simulasi macet** and restart before a test session. After submitting a sheet use **Ulangi cetak** or **Batalkan cetak**. Recovery clears the simulated stall. Test prints are logged and use a single media adjustment outside customer sessions.
- **Rusak** and **Koreksi** post one-sheet adjustments with the displayed reason. **Muat rol** adds a roll. Temporary closure takes effect for the next customer.
- The photo deadline, frame and cut choice are stored in SQLite. An interrupted unpaid simulator purchase is abandoned on relaunch because its provider is in memory.

## Offline boundaries

The consent copy follows `kiosk-consent-2026-07`. The optional phone field is ephemeral and saving is disabled. Stage 4 supplies enrollment, verified cloud role hashes (the RolePins argument to Login), outlet resolution, hours, configuration, upload and share URLs, and WhatsApp delivery. Network status is an offline notice. Exit to Windows is a placeholder. Real payment and hardware drivers are outside this bench.

## Visual sources

The app embeds Regular and Bold from the [Pretendard v1.3.9 release](https://github.com/orioncactus/pretendard/releases/tag/v1.3.9). The SIL OFL 1.1 text is in `src/Bykami.Booth.App/Fonts/LICENSE.txt` and ships beside the fonts' application resources. The kiosk logo is linked read-only. The selfie drawing uses the paths from the kiosk's CC0 Open Doodles asset by Pablo Stanley.

The Windows workflow runs FlaUI on an isolated root and saves the portrait area of the desktop in `booth-screenshots`. The runner's display height determines screenshot resolution. Check touch sizing, live preview pacing and final appearance on the 1080×1920 panel.
