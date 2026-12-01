import { arch, cpus, loadavg, platform, release, totalmem } from 'node:os';

/** The machine a run measured on, which a reader needs to compare two runs. */
export interface Host {
  os: string;
  arch: string;
  cpuModel: string;
  cpus: number;
  memoryMiB: number;
  /** The Bun that runs the benchmark. */
  bun: string;
}

/** The tree a run measured. */
export interface Source {
  commit: string;
  /** Whether the working tree differed from the commit. */
  dirty: boolean;
}

/** The one-, five- and fifteen-minute load averages, and the load ratio: the one-minute average over the CPUs. */
export interface Load {
  avg1: number;
  avg5: number;
  avg15: number;
  ratio: number;
}

export function describeHost(): Host {
  const list = cpus();
  return {
    os: `${platform()} ${release()}`,
    arch: arch(),
    cpuModel: list[0]?.model.trim() ?? 'unknown',
    cpus: list.length,
    memoryMiB: Math.round(totalmem() / 1024 / 1024),
    bun: Bun.version,
  };
}

export function sampleLoad(): Load {
  const [avg1 = 0, avg5 = 0, avg15 = 0] = loadavg();
  const count = Math.max(cpus().length, 1);
  return { avg1: two(avg1), avg5: two(avg5), avg15: two(avg15), ratio: two(avg1 / count) };
}

/** Reads the commit at `root` and whether its tree is dirty. */
export function describeSource(root: string): Source {
  const head = Bun.spawnSync(['git', 'rev-parse', 'HEAD'], { cwd: root });
  const status = Bun.spawnSync(['git', 'status', '--porcelain'], { cwd: root });
  return {
    commit: head.exitCode === 0 ? head.stdout.toString().trim() : 'unknown',
    dirty: status.exitCode !== 0 || status.stdout.toString().trim() !== '',
  };
}

function two(value: number): number {
  return Math.round(value * 100) / 100;
}
