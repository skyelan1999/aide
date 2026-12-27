#!/usr/bin/env python3
"""Fast push/PR gate: compile all packages, critical regressions, then vet.

No Docker image builds, network probes, paid models or exhaustive test runs.
The comprehensive native/race/browser/plugin suites belong to Aide Delivery.
"""
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
PATTERN = (r'^Test(BenchTrialTools|BenchToolScope|BenchChatLifecycle|BenchRetryEvidence|BenchLocalOnly|BenchMissingRunMarker|FileLifecycle|DWGPreview.*|PluginGuide.*|ChangeImpact.*|BusinessFlow.*|Goal.*|ProjectKnowledge.*|Plan.*|MemoryTokens.*|Issue801.*|TypeScript.*|Issue695And697.*|Issue796.*|Issue762.*|StalePID.*|HelperSingleInstance.*|MapWorkbench.*|MapDocument.*|AuthenticationAndOrigin|FileBoundariesAndConflicts|SettingsNeverReturnKey|'
           r'ExecutionDiffLargeArtifactsUseBoundedMemory|ExecutionTextArtifactMatchesProposalTextContract|'
           r'ExecutionCollectPartialFailureRetainsIdempotentReceipts|StaticAuditFixture|'
           r'PrepareArtifacts.*|FilenameLookup.*|ReadProposal.*|ImageView.*|ShellMemory.*|ApplyHistory.*|RunBounded.*|ProcessMemory.*|SessionCandidate.*|'
           r'TerminalCopyContextCanonicalIdentityAndVisibility|TerminalContextPinnedMasterNeverRetargets|'
           r'ReferenceRelayDeadlineOrdering|ReferenceRelayUntrustedPayloadAndCancellation|'
           r'VoiceModelBindings.*|SettingsAutoSavePermissionsPersistence|ExecutionScheduler.*|Incidents.*|ContextRecoverySummaryExtractsWrappedJSON|'
           r'UnverifiedOptimization.*|OptimizationObjective.*|TerminalBenchRelated.*|TerminalBenchFileReviewIncludesRelatedEvidence|TerminalBenchPackageEvidenceRequiresImport|TerminalBenchConditionalPackageImports|'
           r'TerminalBench(MCP|Search|Preflight|Metrics|ApprovalBudget|ExactEdit).*|Bench(Auxiliary|Completion).*|EmptyLengthTransport.*|TokenPlanDeepSeek.*|DeepSeekFlash.*|DeepSeekTokenPlan.*|VolcengineFlash.*|'
           r'BenchWriteAfterCompleteSegmentedRead|BenchCompleteLineRangeCoverage|TerminalBenchImageRecovery.*|'
           r'ParallelReadOnlyToolBatchEligibility|OpenAI.*|AssistantOpenAI(Native.*|RealtimeRelayAndLock)|QwenTTSSettings|QwenCatalogReadOnly|OfficialMarketEnvironmentProxyScope|PluginCommerceCatalogKeepsPublicEntriesAndIntegratesComputerControl|ReleasePublicPluginEvidenceHandoff|NativeMediaSaveFirstVideoInFreshWorkspace|ShellPathGuard.*)$')
COMMANDS = [
    ['go', 'test', '-mod=vendor', '-count=1', '-timeout=5m', '-run=' + PATTERN, './...'],
    ['go', 'vet', '-mod=vendor', './...'],
    ['go', 'test', '-race', '-mod=vendor', '-count=1', '-timeout=3m', './cmd/aide-local-mounts', './internal/localmounts'],
]


def main():
    for command in COMMANDS:
        print('BASIC:', ' '.join(command), flush=True)
        subprocess.run(command, cwd=ROOT, check=True, timeout=600)


if __name__ == '__main__':
    main()
