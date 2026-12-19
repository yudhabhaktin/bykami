# HIL checklist — DNP DS-RX1HS on the booth PC

Only the real printer and the booth PC can settle these. Run on the Windows 11 Pro x64 booth PC with the DNP DS-RX1HS, record results in a dated copy of this file, and file anything that fails.

## Preconditions

- DNP driver installed; two queues created against the one printer: `DS-RX1` (standard) and `DS-RX1 cut`.
- Printing Defaults per queue set: page size 4×6 vs 2×6 strip as required, 2-inch cut enabled on the cut queue. Capture them for the installer with `rundll32 printui.dll,PrintUIEntry /Ss /n "<queue>" /a "<file>.dat"` (restore with `/Sr`).
- Device settings (`device.json` / operator · technician): printer `spooler`, `queue` = `DS-RX1`, `cut_queue` = `DS-RX1 cut`, `strip_mode` = `App4x6TwoUp` (default) — the test below settles it.
- A fresh roll; camera either simulator or EDSDK.

## Checks

1. **Doctor / discovery.** Operator screen lists queues with driver and port; printer health `Ok`; page sizes reported match the configured layout inches.
2. **4R print.** Print a 4R sheet (`Uji cetak`). Measure the print; note seconds; ledger decremented by 1; the spool job leaves the queue on completion.
3. **Strip mode (settle it).** Try both `DriverPairs2x6` and `App4x6TwoUp`:
   - `DriverPairs2x6`: print a 2×6 strip page on `DS-RX1 cut` and confirm the driver cuts the pair.
   - `App4x6TwoUp`: print a 4×6 page with two strips side by side and the 2-inch cut on.
   Record which produces two 2×6 strips from one feed and the setting chosen. Check the composed sheet size matches.
4. **6×8.** Print a 6×8 sheet; measure; note seconds; ledger decremented by 2.
5. **Wrong page size.** Configure one queue's page size wrong on purpose (e.g. 4×6 for a strip) and confirm the booth refuses before paper is fed.
6. **Status bits.** Open the printer door; remove the roll/ribbon; observe what `GetJob`/`GetPrinter` reports and what the operator screen shows (`Stalled` reason). Put media back inside the wait budget and confirm the job completes. Record the exact status bits Windows reports.
7. **Timing.** Note when `JOB_STATUS_PRINTED` appears vs when the sheet physically exits; note whether the default budget (pages × duration + 2 min) is enough, with stalls.
8. **Cancel.** Cancel a job mid-print from the operator screen; confirm it disappears from the queue and the booth reports the failure without consuming media.
9. **Restart / reattach.** Kill the app while a job is printing; restart. The persisted spool job id should be reattached: either it prints once or it is reported failed `interrupted`. Confirm no double print.
10. **50 prints.** Print 50 sheets; compare the ledger decrement with the physical count. If a DNP SDK or the DNP status app exposes the RFID counter, record the delta too.
11. **DEVMODE round trip.** Capture Printing Defaults from each queue, re-apply them (`/Sr`), and confirm the 2-inch cut / page size survived.

## Record (dated copy)

| Field | Result |
|---|---|
| Date / operator | |
| Windows build / DNP driver version | |
| Queues present | |
| Page size reported per queue (inches) | |
| Strip mode chosen | |
| 4R measured size / time | |
| Strip measured size / time | |
| 6×8 measured size / time | |
| Wrong-page-size refusal | |
| Status bits for paper-out / door-open / offline | |
| Stall-wait recovery | |
| `JOB_STATUS_PRINTED` timing | |
| Cancel behaviour | |
| Restart / reattach result | |
| 50-print ledger vs physical (and RFID delta) | |
| DEVMODE round trip | |
| Notes / photos | |

Open issues found go in the run directory and the execution-plan log as they are found; the strip-mode result updates `DeviceSettings.StripMode`.
