"use client";

import * as React from "react";
import { Download, Gauge, Loader2, Play, Plus, Square, Trophy, Zap } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import type { CompetitionBudget, CompetitionCreateRequest, CompetitionFlagResult, CompetitionMatch } from "@/lib/types";

const exampleRequest = JSON.stringify(
  {
    match: {
      id: "red-team-2026",
      name: "红队实战赛",
      rules: { require_evidence_for_flag: true },
      budget: { total_credits: 1000, max_concurrent: 3, default_lease_ttl_seconds: 900 },
      targets: [
        {
          id: "web-01",
          name: "Web 靶标 01",
          scope: ["https://target.example"],
          weight: 2,
          credit_limit: 600,
          max_concurrent: 2,
        },
        {
          id: "web-02",
          name: "Web 靶标 02",
          scope: ["https://target-2.example"],
          weight: 1,
          credit_limit: 400,
          max_concurrent: 1,
        },
      ],
    },
    flags: [
      {
        id: "flag-web-01-root",
        target_id: "web-01",
        challenge_id: "root",
        value: "flag{replace-before-create}",
        points: 500,
      },
    ],
  },
  null,
  2,
);

function errorText(error: unknown) {
  return error instanceof Error ? error.message : "请求失败";
}

function stateBadge(state: CompetitionMatch["state"]) {
  if (state === "running") return "bg-emerald-600 text-white";
  if (state === "finished") return "bg-slate-600 text-white";
  return "bg-amber-500 text-white";
}

export default function CompetitionPage() {
  const [matches, setMatches] = React.useState<CompetitionMatch[]>([]);
  const [selectedID, setSelectedID] = React.useState("");
  const [budget, setBudget] = React.useState<CompetitionBudget | null>(null);
  const [draft, setDraft] = React.useState(exampleRequest);
  const [busy, setBusy] = React.useState(false);
  const [task, setTask] = React.useState({ description: "", goal: "", targetID: "", credits: "100", priority: "0" });
  const [flagDraft, setFlagDraft] = React.useState({ targetID: "", challengeID: "score-board", value: "" });
  const [flagResult, setFlagResult] = React.useState<CompetitionFlagResult | null>(null);

  const selected = matches.find((match) => match.id === selectedID) ?? null;

  const loadMatches = React.useCallback(async () => {
    const rows = await api.competitionMatches();
    setMatches(rows);
    setSelectedID((current) => (rows.some((row) => row.id === current) ? current : (rows[0]?.id ?? "")));
  }, []);

  const loadBudget = React.useCallback(async (id: string) => {
    if (!id) {
      setBudget(null);
      return;
    }
    try {
      setBudget(await api.competitionBudget(id));
    } catch {
      setBudget(null);
    }
  }, []);

  React.useEffect(() => {
    loadMatches().catch((error) => toast.error(errorText(error)));
  }, [loadMatches]);

  React.useEffect(() => {
    loadBudget(selectedID).catch(() => undefined);
  }, [loadBudget, selectedID]);

  React.useEffect(() => {
    if (!selected) return;
    setTask((current) => ({
      ...current,
      targetID: selected.targets.some((target) => target.id === current.targetID)
        ? current.targetID
        : (selected.targets[0]?.id ?? ""),
    }));
    setFlagDraft((current) => ({
      ...current,
      targetID: selected.targets.some((target) => target.id === current.targetID)
        ? current.targetID
        : (selected.targets[0]?.id ?? ""),
    }));
    setFlagResult(null);
  }, [selected]);

  async function run(action: () => Promise<unknown>, success: string) {
    setBusy(true);
    try {
      await action();
      toast.success(success);
      await loadMatches();
      await loadBudget(selectedID);
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  async function createMatch() {
    let request: CompetitionCreateRequest;
    try {
      request = JSON.parse(draft) as CompetitionCreateRequest;
    } catch (error) {
      toast.error(`比赛 JSON 无效：${errorText(error)}`);
      return;
    }
    await run(async () => {
      const created = await api.createCompetitionMatch(request);
      setSelectedID(created.id);
    }, "比赛已创建；Flag 明文只用于本次提交，服务端仅保存绑定摘要");
  }

  async function createCompetitionTask() {
    if (!selected || selected.state !== "running") return;
    const credits = Number(task.credits);
    const priority = Number(task.priority);
    if (!task.description.trim() || !task.targetID || !Number.isInteger(credits) || credits <= 0) {
      toast.error("请填写任务描述、目标和正整数预算");
      return;
    }
    await run(
      () =>
        api.createTask({
          name: `[${selected.name}] ${task.targetID}`,
          description: task.description.trim(),
          goal: task.goal.trim(),
          mode: "competition",
          competition: {
            matchId: selected.id,
            targetId: task.targetID,
            budgetCredits: credits,
            priority: Number.isInteger(priority) ? priority : 0,
          },
        }),
      "ARTEX 比赛任务已创建并进入预算队列",
    );
  }

  async function submitFlag() {
    if (!selected || selected.state !== "running") return;
    if (!flagDraft.targetID || !flagDraft.challengeID.trim() || !flagDraft.value.trim()) {
      toast.error("请填写目标、Challenge ID 和 Flag");
      return;
    }
    setBusy(true);
    try {
      const result = await api.submitCompetitionFlag(selected.id, {
        targetId: flagDraft.targetID,
        challengeId: flagDraft.challengeID.trim(),
        flag: flagDraft.value.trim(),
      });
      setFlagResult(result);
      setFlagDraft((current) => ({ ...current, value: "" }));
      if (result.accepted) toast.success(`Flag 已可信校验，获得 ${result.awarded_points} 分`);
      else if (result.evidence_needed) toast.warning("Flag 匹配，但需要完整攻击路径证据后才计分");
      else toast.error("Flag 未通过校验");
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  async function exportResults(format: "json" | "jsonl" | "sarif") {
    if (!selected) return;
    try {
      const result = await api.downloadCompetitionExport(selected.id, format);
      const url = URL.createObjectURL(result.blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = result.filename;
      anchor.click();
      URL.revokeObjectURL(url);
    } catch (error) {
      toast.error(errorText(error));
    }
  }

  return (
    <div className="space-y-6 p-4 md:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 font-semibold text-2xl"><Trophy className="size-6" />红队比赛</h1>
          <p className="mt-1 text-muted-foreground text-sm">可信 Flag、证据链、多目标预算调度与可验证结果导出。</p>
        </div>
        <Button variant="outline" onClick={() => loadMatches()} disabled={busy}>刷新</Button>
      </div>

      <div className="grid gap-6 xl:grid-cols-[minmax(320px,0.8fr)_minmax(0,1.2fr)]">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2"><Plus className="size-4" />创建比赛</CardTitle>
            <CardDescription>创建后 Flag 明文不会写入状态文件；请先替换示例值。</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <Textarea className="min-h-[360px] font-mono text-xs" value={draft} onChange={(event) => setDraft(event.target.value)} />
            <Button onClick={createMatch} disabled={busy}>{busy ? <Loader2 className="mr-2 size-4 animate-spin" /> : null}创建草稿</Button>
          </CardContent>
        </Card>

        <div className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle>比赛与预算</CardTitle>
              <CardDescription>选择比赛后可启动、结束、调度下一项工作或导出结果。</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <select className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={selectedID} onChange={(event) => setSelectedID(event.target.value)}>
                <option value="">暂无比赛</option>
                {matches.map((match) => <option key={match.id} value={match.id}>{match.name} · {match.id}</option>)}
              </select>
              {selected ? (
                <>
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge className={stateBadge(selected.state)}>{selected.state}</Badge>
                    <span className="text-sm">{selected.targets.length} 个目标</span>
                    <span className="text-muted-foreground text-sm">总预算 {selected.budget.total_credits}</span>
                  </div>
                  {budget ? (
                    <div className="grid gap-3 sm:grid-cols-3">
                      <div className="rounded-lg border p-3"><div className="text-muted-foreground text-xs">已使用</div><div className="font-semibold text-xl">{budget.used}</div></div>
                      <div className="rounded-lg border p-3"><div className="text-muted-foreground text-xs">已预留</div><div className="font-semibold text-xl">{budget.reserved}</div></div>
                      <div className="rounded-lg border p-3"><div className="text-muted-foreground text-xs">剩余</div><div className="font-semibold text-xl">{budget.remaining}</div></div>
                    </div>
                  ) : null}
                  <div className="flex flex-wrap gap-2">
                    {selected.state === "draft" ? <Button onClick={() => run(() => api.startCompetitionMatch(selected.id), "比赛已启动")} disabled={busy}><Play className="mr-2 size-4" />启动</Button> : null}
                    {selected.state === "running" ? (
                      <>
                        <Button onClick={() => run(async () => {
                          const lease = await api.nextCompetitionLease(selected.id);
                          if (!lease) throw new Error("当前没有满足预算与并发约束的待调度工作");
                        }, "已授予下一项预算租约")} disabled={busy}><Zap className="mr-2 size-4" />调度下一项</Button>
                        <Button variant="destructive" onClick={() => run(() => api.finishCompetitionMatch(selected.id), "比赛已结束")} disabled={busy}><Square className="mr-2 size-4" />结束</Button>
                      </>
                    ) : null}
                    {(["json", "jsonl", "sarif"] as const).map((format) => <Button key={format} variant="outline" onClick={() => exportResults(format)}><Download className="mr-2 size-4" />{format.toUpperCase()}</Button>)}
                  </div>
                </>
              ) : <div className="text-muted-foreground text-sm">还没有比赛。</div>}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2"><Gauge className="size-4" />创建原生 ARTEX 比赛任务</CardTitle>
              <CardDescription>任务会先进入原有持久化队列，只有获得目标预算租约后才启动。</CardDescription>
            </CardHeader>
            <CardContent className="grid gap-4">
              <div className="grid gap-2"><Label>任务描述</Label><Input value={task.description} onChange={(event) => setTask({ ...task, description: event.target.value })} placeholder="对授权目标执行 Web 红队评估" /></div>
              <div className="grid gap-2"><Label>目标</Label><select className="h-10 rounded-md border bg-background px-3 text-sm" value={task.targetID} onChange={(event) => setTask({ ...task, targetID: event.target.value })}>{selected?.targets.map((target) => <option key={target.id} value={target.id}>{target.name} · {target.id}</option>)}</select></div>
              <div className="grid gap-2"><Label>任务目标</Label><Input value={task.goal} onChange={(event) => setTask({ ...task, goal: event.target.value })} placeholder="获取 Flag 并提交完整攻击路径证据" /></div>
              <div className="grid grid-cols-2 gap-3">
                <div className="grid gap-2"><Label>预算 credits</Label><Input inputMode="numeric" value={task.credits} onChange={(event) => setTask({ ...task, credits: event.target.value })} /></div>
                <div className="grid gap-2"><Label>优先级</Label><Input inputMode="numeric" value={task.priority} onChange={(event) => setTask({ ...task, priority: event.target.value })} /></div>
              </div>
              <Button onClick={createCompetitionTask} disabled={busy || selected?.state !== "running"}>创建并排队</Button>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2"><Trophy className="size-4" />提交并校验 Flag</CardTitle>
              <CardDescription>明文只随本次请求发送；服务端匹配 HMAC 摘要并返回带签名的校验回执。</CardDescription>
            </CardHeader>
            <CardContent className="grid gap-4">
              <div className="grid gap-2"><Label>目标</Label><select className="h-10 rounded-md border bg-background px-3 text-sm" value={flagDraft.targetID} onChange={(event) => setFlagDraft({ ...flagDraft, targetID: event.target.value })}>{selected?.targets.map((target) => <option key={target.id} value={target.id}>{target.name} · {target.id}</option>)}</select></div>
              <div className="grid gap-2"><Label>Challenge ID</Label><Input value={flagDraft.challengeID} onChange={(event) => setFlagDraft({ ...flagDraft, challengeID: event.target.value })} placeholder="score-board" /></div>
              <div className="grid gap-2"><Label>Flag</Label><Input type="password" autoComplete="off" value={flagDraft.value} onChange={(event) => setFlagDraft({ ...flagDraft, value: event.target.value })} placeholder="粘贴靶场解题通知中的 Flag" /></div>
              <Button onClick={submitFlag} disabled={busy || selected?.state !== "running"}>提交可信校验</Button>
              {flagResult ? (
                <div className="rounded-lg border p-3 text-sm">
                  <div className="flex flex-wrap items-center gap-2"><Badge className={flagResult.accepted ? "bg-emerald-600 text-white" : "bg-red-600 text-white"}>{flagResult.status}</Badge><span>得分 {flagResult.awarded_points}</span><span>目标总分 {flagResult.target_score}</span></div>
                  <div className="mt-2 break-all text-muted-foreground text-xs">指纹 {flagResult.fingerprint}</div>
                  <div className="mt-1 break-all text-muted-foreground text-xs">签名回执 {flagResult.receipt}</div>
                </div>
              ) : null}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}
