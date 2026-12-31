#!/usr/bin/env node
// What a CI run spent its time on, as Markdown for the run's summary page.
//
//   ci-times.mjs packages <log>   the slowest packages in the output of go test
//   ci-times.mjs jobs             the slowest jobs and steps of this run, and how
//                                 long each job waited for a machine, against
//                                 the last runs on main
//
// It reports and never fails a run: the caller sets continue-on-error.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const SHOWN = 15;
const RUNS_COMPARED = 5;

const clock = (seconds) =>
  seconds < 60
    ? `${Math.round(seconds)}s`
    : `${Math.floor(seconds / 60)}m${String(Math.round(seconds % 60)).padStart(2, "0")}s`;

const median = (values) => {
  const sorted = [...values].sort((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2
    ? sorted[middle]
    : (sorted[middle - 1] + sorted[middle]) / 2;
};

const table = (head, rows) =>
  [head, head.map(() => "---"), ...rows]
    .map((cells) => `| ${cells.join(" | ")} |`)
    .join("\n");

export function packages(log) {
  const found = [
    ...log.matchAll(/^(ok|FAIL)\s+(\S+\/\S+)\s+(\d+\.\d+)s/gm),
  ].map(([, , name, seconds]) => ({
    name: name.replace(/^github\.com\/[^/]+\/[^/]+\//, ""),
    seconds: Number(seconds),
  }));
  if (found.length === 0) {
    return "No package times in the output of go test.";
  }
  const total = found.reduce((sum, entry) => sum + entry.seconds, 0);
  const slowest = found.sort((a, b) => b.seconds - a.seconds).slice(0, SHOWN);
  return [
    `### The slowest of ${found.length} Go packages, ${clock(total)} together`,
    "",
    table(
      ["Package", "Time"],
      slowest.map((entry) => [`\`${entry.name}\``, clock(entry.seconds)]),
    ),
  ].join("\n");
}

const between = (from, to) => (Date.parse(to) - Date.parse(from)) / 1000;

const finished = (job) =>
  job.status === "completed" && job.steps?.length > 0 && job.started_at;

export function jobs(current, before) {
  const usual = new Map();
  for (const job of before.flat().filter(finished)) {
    if (job.conclusion === "success") {
      const seen = usual.get(job.name) ?? [];
      usual.set(job.name, [...seen, between(job.started_at, job.completed_at)]);
    }
  }
  const rows = current
    .filter(finished)
    .map((job) => ({
      name: job.name,
      took: between(job.started_at, job.completed_at),
      waited: between(job.created_at, job.started_at),
      steps: job.steps.filter((step) => step.completed_at && step.started_at),
    }))
    .sort((a, b) => b.took - a.took);
  const against = (row) => {
    if (!usual.has(row.name)) {
      return "new";
    }
    const change = row.took - median(usual.get(row.name));
    return `${change < 0 ? "-" : "+"}${clock(Math.abs(change))}`;
  };
  const steps = rows
    .flatMap((row) =>
      row.steps.map((step) => ({
        job: row.name,
        name: step.name,
        took: between(step.started_at, step.completed_at),
      })),
    )
    .sort((a, b) => b.took - a.took)
    .slice(0, SHOWN);
  const lost = current.filter(
    (job) => job.conclusion === "cancelled" && !(job.steps?.length > 0),
  );
  const out = [
    "### Jobs",
    "",
    table(
      [
        "Job",
        "Time",
        `Against main's last ${before.length}`,
        "Waited for a machine",
      ],
      rows
        .slice(0, SHOWN)
        .map((row) => [
          row.name,
          clock(row.took),
          against(row),
          clock(row.waited),
        ]),
    ),
    "",
    "### Steps",
    "",
    table(
      ["Step", "Job", "Time"],
      steps.map((step) => [step.name, step.job, clock(step.took)]),
    ),
  ];
  if (lost.length > 0) {
    out.push("", `Got no machine: ${lost.map((job) => job.name).join(", ")}`);
  }
  return out.join("\n");
}

async function ask(path) {
  const { GITHUB_API_URL, GITHUB_REPOSITORY, GITHUB_TOKEN } = process.env;
  const answer = await fetch(
    `${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/${path}`,
    {
      headers: {
        accept: "application/vnd.github+json",
        authorization: `Bearer ${GITHUB_TOKEN}`,
      },
      signal: AbortSignal.timeout(10_000),
    },
  );
  if (!answer.ok) {
    throw new Error(`${path}: HTTP ${answer.status}`);
  }
  return answer.json();
}

const jobsOf = async (run) =>
  (await ask(`actions/runs/${run}/jobs?per_page=100`)).jobs;

async function main([what, file]) {
  if (what === "packages") {
    return packages(readFileSync(file, "utf8"));
  }
  if (what === "jobs") {
    const last = await ask(
      `actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=${RUNS_COMPARED}`,
    );
    const [current, ...before] = await Promise.all(
      [
        process.env.GITHUB_RUN_ID,
        ...last.workflow_runs.map((run) => run.id),
      ].map(jobsOf),
    );
    return jobs(current, before);
  }
  throw new Error("usage: ci-times.mjs packages <log> | jobs");
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  console.log(await main(process.argv.slice(2)));
}
