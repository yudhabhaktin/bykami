# Stage 1 test coverage

Paths in the first column are relative to `agent/internal/`. Native cases live in `Bykami.Booth.Core.Tests`. Each row groups the Go cases that exercise a shared behaviour. The notes identify partial ports and changed expectations.

| Go tests | Native cases | Scope |
|---|---|---|
| `store/store_test.go`<br>`TestOpenIsIdempotent` | StorageTests.Reopen |  |
| `store/store_test.go`<br>`TestOnlyOneSessionMayBeOpen`<br>`TestClosedAtMustMatchState`<br>`TestPhoneRequiresConsent`<br>`TestMarketingConsentDefaultsToNo`<br>`TestPhotoContentHashIsUnique`<br>`TestPhotoMayBeOrphaned`<br>`TestOpenSessionMustBePaid`<br>`TestPaymentAmountMustBePositive`<br>`TestPaymentExternalIDIsUnique` | DomainTests, IngestTests.StragglerOrOrphan | Includes content deduplication through ON CONFLICT. |
| `store/store_test.go`<br>`TestFailedPrintJobMustSayWhy`<br>`TestMediaLedgerIsAppendOnly`<br>`TestMediaSignFollowsKind` | PrintTests.AppendOnly |  |
| `session/session_test.go`<br>`TestStartRefusesASecondSession`<br>`TestShutterIsLockedUntilPaid`<br>`TestMarkPaidIsIdempotent`<br>`TestAbandonFreesTheBooth`<br>`TestAbandonRefusesAPaidSession`<br>`TestStartCarriesThePackageOntoTheSession`<br>`TestStartDefaultsTheTakeLimit`<br>`TestCloseIsIdempotent`<br>`TestAttribute`<br>`TestAttributeIgnoresFramesOlderThanTheSession`<br>`TestAttributePrefersTheOpenSession`<br>`TestMayFireStopsAtTheTakeLimit`<br>`TestFramesInTheSameSecondKeepCaptureOrder` | DomainTests | Same-second order uses Photos.cs. |
| `session/session_test.go`<br>`TestRecordDeliveryNeedsConsent`<br>`TestRecordDeliveryDefaultsMarketingToNo` | CompatibilityTests.ConsentRequiredAndMarketingDefaultsOff | Persistence only. |
| `payment/payment_test.go`<br>`TestSettlementReleasesTheShutter`<br>`TestExpiryIsDecidedLocally`<br>`TestRefreshIsIdempotentAfterSettlement`<br>`TestAutoSettleSettlesWithoutBeingTold`<br>`TestNoProviderIsARefusal`<br>`TestCreateRejectsANonPositiveAmount`<br>`TestSimulatedPayloadIsObviouslyFake` | DomainTests.SettlementIsPulledAndFinal, LatestAndAutoSettle, OneLiveAndAbandon |  |
| `ingest/ingest_test.go`<br>`TestIngestFilesAFrameIntoItsSession`<br>`TestTruncatedFileIsNotIngestedUntilComplete`<br>`TestGrowingFileIsNotIngested`<br>`TestNonJPEGFilesAreIgnored`<br>`TestUppercaseExtensionIsIngested`<br>`TestMissingHotFolderIsNotAnError` | IngestTests.WaitForStableAndEoi |  |
| `ingest/ingest_test.go`<br>`TestFrameWithNoSessionBecomesAnOrphan`<br>`TestStragglerAttachesWithinTheGraceWindow` | IngestTests.StragglerOrOrphan |  |
| `ingest/ingest_test.go`<br>`TestRecoverAdoptsFilesWithNoRow`<br>`TestRecoverLeavesAnUnreadableFileInPlace`<br>`TestDuplicateBytesAreDiscarded`<br>`TestDuplicateIsKeptWhenTheRecordedCopyIsMissing` | IngestTests.RecoveryAndDuplicateSafety |  |
| `printer/printer_test.go`<br>`TestSheetsPerLayout`<br>`TestFedIsNotTheSameAsSheets`<br>`TestRollCoversTheBoothCatalogue` | PrintTests.Layouts, CompatibilityTests.RestartPreservesTicketsAndReleasesUnticketedCopies |  |
| `printer/printer_test.go`<br>`TestPrintConsumesMedia`<br>`TestSubmitRefusesWhenTheRollCannotCoverIt`<br>`TestQueuedSheetsAreCountedAgainstTheRoll`<br>`TestFailedJobRecordsWhyAndConsumesNothing`<br>`TestJobsPrintInOrder`<br>`TestMediaAdjustmentNeedsAReason`<br>`TestSubmitRejectsAnUnknownLayout`<br>`TestSubmitRequiresAComposedSheet`<br>`TestSheetPathIsPersisted` | PrintTests.QueueAndStock, AppendOnly | Queue and ledger only. Failure comes from the caller. |
| `printer/printer_test.go`<br>`TestRestartFailsInterruptedJobs` | CompatibilityTests.RestartPreservesTicketsAndReleasesUnticketedCopies | Persisted tickets survive for reattachment. Only unticketed interruptions fail here. |
| `printer/spooler_test.go`<br>`TestQueueForRefusesTheOtherFormat`<br>`TestPageFitsCatchesTheWrongPageSize`<br>`TestPageFitsAllowsADriverThatReportsNothing` | PrintTests.QueueAndStock, Layouts | Queue selection and size checks only. |
| `purge/purge_test.go`<br>`TestSweepDeletesOriginalsPastRetention`<br>`TestSweepToleratesAMissingFile`<br>`TestSweepDeletesOldComposedSheets`<br>`TestSweepDeletesAnAnimatedSheetWithTheSheets`<br>`TestSweepDeletesTheClipWithItsPhoto` | RetentionTests | Linked derivative waits for server acknowledgement. Clips use file age and pending uploads survive. |
| `framesync/framesync_test.go`<br>`TestSyncInstallsAPublishedFrame`<br>`TestASecondSyncDownloadsNothingAndDoesNotReload`<br>`TestWithdrawingAFrameRemovesItFromTheBooth`<br>`TestChangedArtworkIsReinstalled`<br>`TestArtworkThatDoesNotMatchItsHashIsRefused`<br>`TestAnIdThatIsNotASafeDirectoryNameIsRefused`<br>`TestSafeID`<br>`TestAFailedSyncLeavesTheInstalledFramesAlone` | FrameTests | Local sync with a download callback. No HTTP or reporting. |
| `update/update_test.go`<br>`TestPollSameVersionDoesNothing`<br>`TestPollMismatchedVersionAttemptsUpdate`<br>`TestPollTamperedAssetNeverReachesSwapper`<br>`TestPollBusyDefers`<br>`TestPollNoAnswerDefers` | UpdateTests.FloorsWindowAndIdle, SignedBytesAndAsset | Planner and verification only. Unknown session status defers. |
| `update/update_test.go`<br>`TestPollPastBoundInstallsAnyway` | UpdateTests.EvenPastTheOldBoundNeverInstallUntilSessionEnds | Owner override reverses the Go expectation for urgent and ordinary updates. |
| `release/release_test.go`<br>`TestVerifyHappyPath`<br>`TestVerifyTamperedAssetFails`<br>`TestVerifyWrongSignatureFails` | UpdateTests.SignedBytesAndAsset | Booth manifest and P-256 replace the Go signing format. |
| `catalog/catalog_test.go`<br>`TestAllPackagesValidate`<br>`TestGet`<br>`TestOnlyIsTheOnePackageTheBoothSells`<br>`TestTheBoothMatchesTheMarketingCatalogue` | DomainTests.CatalogAndSnapshot, CompatibilityTests.CatalogMatchesFrozenGoAndMarketing |  |

The source for each group is the corresponding `.go` file, plus `payment/sim.go`, `photo/photo.go`, `catalog/packages.json`, and the six SQL migrations in `store/migrations/`. The session authorization and reprint rules also follow plan Appendix A.

Additional native cases cover schema parity, migration backups, pending reprint reuse, allowance refusal, local cache precedence, signature domain separation, secure version floors and outlet hours. Later stages own driver execution, report transport, feed discovery, swap and restart, rollback and health polling.

### Imaging reference files

Run `sh booth/tests/goldens.sh` from the repository root with the agent Go toolchain.
The script copies the Go sources to a fresh temporary module, replacing only
the sheet JPEG write with a lossless PNG dump. It leaves the temporary module
for inspection. Each template's asli PNG is complete. Other PNGs contain
per-channel RGB residuals modulo 256 against asli, with opaque alpha. Tests
reconstruct every pixel before comparison. Keep these files and the embedded
templates in sync when artwork changes.

The six deterministic JPEGs alternate landscape and portrait with different
chroma and stepped luminance ramps. They exercise cover upscaling. The larger
seventh JPEG carries APP1 and exercises downscaling through Go derive.File.
The compose bound of 2 applies to these inputs only. Skia cubic sampling and
Go's scale-dependent Catmull-Rom kernel differ on reduction. Earlier trials
with larger ramps reached 3. Derivatives compare decoded q85 JPEGs (limit 5
to allow codec rounding). Use `--logger "console;verbosity=detailed"` to
see measurements.
