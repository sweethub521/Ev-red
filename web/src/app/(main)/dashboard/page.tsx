"use client";

import * as React from "react";
import Link from "next/link";
import { ArrowUpRight, ChevronRight, Crosshair, FileCheck2, Radar, ShieldCheck, Target, Trophy } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { api } from "@/lib/api";
import type { CompetitionMatch, Finding, Task } from "@/lib/types";

function stateText(state: CompetitionMatch["state"]) {
  return state === "running" ? "进行中" : state === "finished" ? "已结束" : "待启动";
}

function stateClass(state: CompetitionMatch["state"]) {
  return state === "running"
    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-500"
    : state === "finished"
      ? "border-slate-500/30 bg-slate-500/10 text-slate-400"
      : "border-amber-500/30 bg-amber-500/10 text-amber-500";
}

function recentLabel(task: Task) {
  return task.name || task.description || `任务 #${task.id}`;
}

export default function DashboardPage() {
  const [matches, setMatches] = React.useState<CompetitionMatch[]>([]);
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [findings, setFindings] = React.useState<Finding[]>([]);
  const [loading, setLoading] = React.useState(true);

  const load = React.useCallback(async () => {
    try {
      const [nextMatches, taskResult, nextFindings] = await Promise.all([
        api.competitionMatches(),
        api.tasks(),
        api.findings(),
      ]);
      setMatches(nextMatches);
      setTasks(taskResult.tasks);
      setFindings(nextFindings);
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 12_000);
    return () => window.clearInterval(timer);
  }, [load]);

  const running = matches.filter((match) => match.state === "running");
  const activeTasks = tasks.filter((task) => ["running", "pending", "queued"].includes(String(task.status).toLowerCase()));
  const confirmed = findings.filter((finding) => finding.status === "confirmed").length;
  const priorityFindings = findings.filter((finding) => ["high", "critical"].includes(String(finding.severity).toLowerCase())).length;

  return (
    <main className="evred-console mx-auto max-w-7xl space-y-5">
      <section className="evred-hero overflow-hidden rounded-2xl border p-6 md:p-8">
        <div className="relative z-10 flex flex-col justify-between gap-6 md:flex-row md:items-end">
          <div>
            <div className="mb-3 flex items-center gap-2 text-xs font-semibold tracking-[0.16em] text-red-400 uppercase">
              <span className="inline-block size-2 animate-pulse rounded-full bg-red-500" /> Live operation status
            </div>
            <h1 className="text-3xl font-bold tracking-tight md:text-4xl">红队比赛指挥台</h1>
            <p className="mt-3 max-w-2xl text-sm leading-6 text-muted-foreground">统一查看赛程、预算、攻击任务与可信 Flag 结果。仅对已授权目标开展演练。</p>
          </div>
          <div className="flex gap-2">
            <Button asChild className="bg-red-600 text-white hover:bg-red-500"><Link href="/function/competition"><Trophy className="size-4" />进入比赛中心</Link></Button>
            <Button asChild variant="outline"><Link href="/function/tasks">查看任务<ArrowUpRight className="size-4" /></Link></Button>
          </div>
        </div>
      </section>

      <section className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {[
          [Radar, "活跃赛事", String(running.length), "正在进行的比赛"],
          [Target, "攻击任务", String(activeTasks.length), "运行中或等待调度"],
          [FileCheck2, "可信发现", String(confirmed), "已确认的攻击证据"],
          [ShieldCheck, "高优先级", String(priorityFindings), "高危与严重发现"],
        ].map(([Icon, label, value, description]) => {
          const MetricIcon = Icon as typeof Radar;
          return <Card key={label as string} className="evred-metric border"><CardContent className="flex items-start justify-between p-5"><div><p className="text-xs text-muted-foreground">{label as string}</p><p className="mt-2 text-3xl font-bold tabular-nums">{value as string}</p><p className="mt-1 text-[11px] text-muted-foreground">{description as string}</p></div><span className="rounded-lg bg-red-500/10 p-2.5 text-red-500"><MetricIcon className="size-4" /></span></CardContent></Card>;
        })}
      </section>

      <section className="grid gap-5 lg:grid-cols-5">
        <Card className="lg:col-span-3"><CardContent className="p-0">
          <div className="flex items-center justify-between border-b px-5 py-4"><div><p className="text-sm font-semibold">赛程态势</p><p className="mt-0.5 text-xs text-muted-foreground">比赛目标、预算和 Flag 校验均从服务端实时读取</p></div><Link href="/function/competition" className="text-xs font-medium text-red-500 hover:text-red-400">全部赛事</Link></div>
          <div className="divide-y">
            {matches.slice(0, 5).map((match) => <Link key={match.id} href="/function/competition" className="flex items-center gap-3 px-5 py-4 transition-colors hover:bg-muted/45"><span className="rounded-lg bg-red-500/10 p-2 text-red-500"><Crosshair className="size-4" /></span><span className="min-w-0 flex-1"><span className="block truncate text-sm font-medium">{match.name}</span><span className="mt-1 block text-xs text-muted-foreground">{match.targets.length} 个目标 · 总预算 {match.budget.total_credits}</span></span><Badge variant="outline" className={stateClass(match.state)}>{stateText(match.state)}</Badge><ChevronRight className="size-4 text-muted-foreground" /></Link>)}
            {!loading && matches.length === 0 && <Empty text="还没有创建比赛。先在比赛中心导入你的赛题与目标。" />}{loading && <Empty text="正在同步比赛态势…" />}
          </div>
        </CardContent></Card>
        <Card className="lg:col-span-2"><CardContent className="p-0">
          <div className="border-b px-5 py-4"><p className="text-sm font-semibold">最新攻击任务</p><p className="mt-0.5 text-xs text-muted-foreground">比赛任务会受目标预算与并发上限约束</p></div>
          <div className="divide-y">
            {tasks.slice(0, 5).map((task) => <Link key={task.id} href={`/function/tasks/${task.id}`} className="block px-5 py-3.5 transition-colors hover:bg-muted/45"><div className="flex items-center justify-between gap-3"><span className="truncate text-sm font-medium">{recentLabel(task)}</span><span className="shrink-0 text-[10px] font-medium uppercase text-muted-foreground">{String(task.status || "ready")}</span></div><p className="mt-1 truncate text-xs text-muted-foreground">{task.competition_target_id ? `比赛目标：${task.competition_target_id}` : "常规演练任务"}</p></Link>)}
            {!loading && tasks.length === 0 && <Empty text="暂无攻击任务。" />}{loading && <Empty text="正在加载任务…" />}
          </div>
        </CardContent></Card>
      </section>
    </main>
  );
}

function Empty({ text }: { text: string }) { return <div className="px-5 py-9 text-center text-sm text-muted-foreground">{text}</div>; }
