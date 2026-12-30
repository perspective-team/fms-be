// Every Redis stream, channel and key name of @fms/shared (channels.ts, telemetry.ts), keyed by
// the Go identifier in internal/realtime/channels.go. Functions are called with "DT-01" and 12.
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

const shared = (file: string): Promise<Record<string, any>> =>
  import(pathToFileURL(join(process.env.OLD_REPO as string, 'packages/shared/src', file)).href);

export async function build(ctx: Ctx): Promise<void> {
  const { STREAMS, STREAM_MAXLEN, CONSUMER_GROUPS, channelsFor, KEYS } = await shared('channels.ts');
  const CHANNELS = channelsFor('bka');
  const { STREAM_DATA_FIELD } = await shared('telemetry.ts');
  const values: Record<string, unknown> = {
    StreamTelemetryRaw: STREAMS.telemetryRaw,
    StreamOps: STREAMS.ops,
    StreamMaxLenTelemetryRaw: STREAM_MAXLEN.telemetryRaw,
    StreamMaxLenOps: STREAM_MAXLEN.ops,
    GroupWorker: CONSUMER_GROUPS.worker,
    StreamMapconvJobs: STREAMS.mapconvJobs,
    StreamMaxLenMapconvJobs: STREAM_MAXLEN.mapconvJobs,
    GroupMapconv: CONSUMER_GROUPS.mapconv,
    StreamDataField: STREAM_DATA_FIELD,
    ChannelSimCommand: CHANNELS.simCommand,
    ChannelUIEvents: CHANNELS.uiEvents,
    ChannelUIUnit: CHANNELS.uiUnit('DT-01'),
    KeyLiveUnit: KEYS.liveUnit('DT-01'),
    KeyLiveSnapshot: KEYS.liveSnapshot,
    KeyLiveKpiShift: KEYS.liveKpiShift,
    KeySimClock: KEYS.simClock,
    KeySimState: KEYS.simState,
    KeyWorkerState: KEYS.workerState,
    KeyTabletSeen: KEYS.tabletSeen(12),
    KeyTabletPinFails: KEYS.tabletPinFails('DT-01'),
    KeyAccessVersion: KEYS.accessVersion,
    KeyShiftSchedule: KEYS.shiftSchedule,
    KeyShiftScheduleVersion: KEYS.shiftScheduleVersion,
    KeyTabletExpected: KEYS.tabletExpected('DT-01'),
    KeyLoginRateLimit: KEYS.loginAttempts('budi'),
    KeyLoginRateLimitIP: KEYS.loginAttemptsIp('budi', '10.0.0.1'),
  };
  // A name added on the TS side must show up here, not be skipped silently.
  const counts = [STREAMS, STREAM_MAXLEN, CONSUMER_GROUPS, CHANNELS, KEYS].map((o) => Object.keys(o).length);
  const total = counts.reduce((a, b) => a + b, 0) + 1;
  if (total !== Object.keys(values).length) throw new Error(`channels.ts has ${total} names, case maps ${Object.keys(values).length}`);
  for (const [name, v] of Object.entries(values)) ctx.case('value', name, { name }, () => v);
}
