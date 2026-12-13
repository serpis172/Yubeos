import { lazy, Suspense, useEffect, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useT, type Key } from "../i18n";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { ApiError, createVM, deleteVM, getVMHost, listVMs, openVMConsole, vmAction } from "../lib/api";
import { LoadError } from "../components/LoadError";
import { SkeletonTable } from "../components/Skeleton";
import styles from "../pages/Page.module.css";

// xterm.js is heavy: load the console only when someone opens one.
const VMConsole = lazy(() => import("./VMConsole"));

const fmtGiB = (n: number): string => `${n < 10 ? n.toFixed(1) : Math.round(n)} GiB`;

const fmtMiB = (n: number): string => (n >= 1024 ? `${(n / 1024).toFixed(1)} GiB` : `${Math.round(n)} MiB`);

const stateKey = (state: string): Key =>
  (`vms.state.${["running", "stopped", "paused", "crashed"].includes(state) ? state : "unknown"}`) as Key;

/** Virtual Machines (docs/modules/vms.md): list, create, start/shutdown/force-stop, console and delete domains. */
export function VMsPage() {
  return (
    <StepUpProvider>
      <VMsPageInner />
    </StepUpProvider>
  );
}

function VMsPageInner() {
  const t = useT();
  const stepUp = useStepUp();
  const qc = useQueryClient();
  const host = useQuery({ queryKey: ["vm-host"], queryFn: ({ signal }) => getVMHost(signal), retry: false });
  const list = useQuery({ queryKey: ["vms"], queryFn: ({ signal }) => listVMs(signal), refetchInterval: 10_000, retry: false });

  const [name, setName] = useState("");
  const [os, setOS] = useState("");
  const [vcpus, setVCPUs] = useState(2);
  const [memory, setMemory] = useState(2048);
  const [disk, setDisk] = useState(20);
  const [extraDisks, setExtraDisks] = useState<number[]>([]);
  const [gpu, setGPU] = useState<"none" | "virtio" | "virgl">("virtio");
  const [iso, setISO] = useState("");
  const [start, setStart] = useState(true);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [consoleSession, setConsoleSession] = useState<{ vm: string; id: string } | null>(null);

  useEffect(() => { document.title = `${t("vms.title")} · Yubeos`; }, [t]);

  const fail = (e: unknown) => setError(e instanceof ApiError ? e.message : t("vms.actionFailed"));

  const create = async (e: FormEvent) => {
    e.preventDefault();
    setBusy("create"); setError(""); setNotice("");
    try {
      await createVM({ name, os, vcpus, memoryMiB: memory, diskGiB: disk, extraDiskGiB: extraDisks, gpu, iso: iso || undefined, start });
      setName(""); setExtraDisks([]);
      setNotice(t("vms.created"));
      await qc.invalidateQueries();
    } catch (e) { fail(e); } finally { setBusy(""); }
  };

  const act = async (vm: string, action: "start" | "shutdown" | "stop") => {
    setBusy(vm); setError(""); setNotice("");
    try { await vmAction(vm, action); await qc.invalidateQueries(); }
    catch (e) { fail(e); } finally { setBusy(""); }
  };

  const remove = async (vm: string) => {
    if (!window.confirm(t("vms.deleteConfirm", { name: vm }))) return;
    const typed = window.prompt(t("vms.deleteTyped", { name: vm }));
    if (typed === null) return;
    setBusy(vm); setError(""); setNotice("");
    try {
      // The server requires a fresh step-up for deletions: run the request inside the step-up challenge.
      await stepUp(() => deleteVM(vm, typed));
      await qc.invalidateQueries();
    } catch (e) {
      if (!(e instanceof Error && e.message === "cancelled")) fail(e);
    } finally { setBusy(""); }
  };

  const openConsole = async (vm: string) => {
    setError("");
    try {
      // The console ticket is issued by a normal POST, so the step-up dialog can run before the socket opens.
      const ticket = await stepUp(() => openVMConsole(vm));
      setConsoleSession({ vm, id: ticket.id });
    } catch (e) {
      if (!(e instanceof Error && e.message === "cancelled")) fail(e);
    }
  };

  const items = list.data?.items ?? [];
  const isos = host.data?.isos ?? [];

  return (
    <section className={styles.page}>
      <h1>{t("vms.title")}</h1>
      <p className={styles.hint}>{t("vms.intro")}</p>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {notice && <p className={styles.success} role="status">{notice}</p>}
      {host.data && !host.data.available && (
        <p className={styles.notice} role="status">{t("vms.unavailable", { reason: host.data.reason ?? "" })}</p>
      )}
      {host.data?.available && (
        <p className={styles.muted}>
          {t("vms.diskDir", { dir: host.data.diskDir ?? "" })} · {t("vms.isoDir", { dir: host.data.isoDir ?? "" })}
        </p>
      )}
      {host.isError && <LoadError message={t("vms.loadFailed")} onRetry={() => void host.refetch()} />}

      <h2>{t("vms.list")}</h2>
      {list.isPending && <div className={styles.card} aria-busy="true"><SkeletonTable rows={4} cols={4} label={t("vms.loading")} /></div>}
      {list.isError && <LoadError message={t("vms.loadFailed")} onRetry={() => void list.refetch()} />}
      {list.data && items.length === 0 && <div className={styles.card}><p className={styles.muted}>{t("vms.empty")}</p></div>}

      <ul className={styles.list}>
        {items.map((vm) => {
          const sizeGiB = vm.disks.reduce((n, d) => n + Number(d.sizeGiB), 0);
          const usedGiB = vm.disks.reduce((n, d) => n + Number(d.usedGiB), 0);
          return (
            <li key={vm.name} className={styles.item}>
              <div className={styles.grow}>
                <strong>{vm.name}</strong>
                <span className={styles.muted}>
                  {vm.os || t("vms.osUnknown")} · {vm.vcpus} vCPU · {fmtMiB(vm.memoryMiB)} RAM · {fmtGiB(sizeGiB)} {t("vms.disks")}
                  {vm.iso ? ` · ${vm.iso}` : ""}
                </span>
                <span className={styles.muted}>
                  {vm.state === "running"
                    ? `${t("vms.cpuUsage")} ${vm.stats.cpuPct.toFixed(1)}% · ${t("vms.memUsage")} ${fmtMiB(vm.stats.memUsedMiB)} · ${t("vms.diskUsage")} ${fmtGiB(usedGiB)}/${fmtGiB(sizeGiB)}`
                    : t("vms.notRunning")}
                </span>
                {vm.disks.length > 0 && (
                  <span className={styles.muted}>
                    {vm.disks.map((d) => `${d.target} ${fmtGiB(Number(d.usedGiB))}/${fmtGiB(Number(d.sizeGiB))}`).join(" · ")}
                    {vm.gpu !== "none" ? ` · GPU ${vm.gpu}` : ""}
                    {vm.autostart ? ` · ${t("vms.autostart")}` : ""}
                  </span>
                )}
              </div>
              <span className={`${styles.pill} ${vm.state === "running" ? styles.ok : vm.state === "crashed" ? styles.fail : ""}`}>
                {t(stateKey(vm.state))}
              </span>
              <button className={styles.secondary} disabled={vm.state !== "running" || busy === vm.name} onClick={() => void openConsole(vm.name)}>
                {t("vms.console")}
              </button>
              {vm.state === "running" ? (
                <>
                  <button className={styles.secondary} disabled={busy === vm.name} onClick={() => void act(vm.name, "shutdown")}>
                    {t("vms.shutdown")}
                  </button>
                  <button className={styles.secondary} disabled={busy === vm.name} onClick={() => void act(vm.name, "stop")}>
                    {t("vms.stop")}
                  </button>
                </>
              ) : (
                <button className={styles.button} disabled={busy === vm.name} onClick={() => void act(vm.name, "start")}>
                  {t("vms.start")}
                </button>
              )}
              <button className={styles.danger} disabled={busy === vm.name} onClick={() => void remove(vm.name)}>
                {t("vms.delete")}
              </button>
            </li>
          );
        })}
      </ul>
      {list.data && <p className={styles.muted}>{t("vms.refreshHint")}</p>}

      <form className={styles.card} onSubmit={create}>
        <h2>{t("vms.new")}</h2>
        <div className={styles.row}>
          <div className={styles.field}>
            <label htmlFor="vm-name">{t("vms.name")}</label>
            <input id="vm-name" value={name} onChange={(e) => setName(e.target.value)} required placeholder="media-server" />
            <span className={styles.muted}>{t("vms.nameHint")}</span>
          </div>
          <div className={styles.field}>
            <label htmlFor="vm-os">{t("vms.os")}</label>
            <input id="vm-os" value={os} maxLength={60} onChange={(e) => setOS(e.target.value)} placeholder={t("vms.osPlaceholder")} />
          </div>
        </div>
        <div className={styles.row}>
          <div className={styles.field}>
            <label htmlFor="vm-vcpus">{t("vms.vcpus")}</label>
            <input id="vm-vcpus" type="number" min={1} max={32} value={vcpus}
                   onChange={(e) => setVCPUs(Number(e.target.value))} required />
          </div>
          <div className={styles.field}>
            <label htmlFor="vm-memory">{t("vms.memory")}</label>
            <input id="vm-memory" type="number" min={256} max={262144} step={128} value={memory}
                   onChange={(e) => setMemory(Number(e.target.value))} required />
          </div>
          <div className={styles.field}>
            <label htmlFor="vm-gpu">{t("vms.gpu")}</label>
            <select id="vm-gpu" value={gpu} onChange={(e) => setGPU(e.target.value as "none" | "virtio" | "virgl")}>
              <option value="none">{t("vms.gpu.none")}</option>
              <option value="virtio">{t("vms.gpu.virtio")}</option>
              <option value="virgl">{t("vms.gpu.virgl")}</option>
            </select>
          </div>
        </div>
        <div className={styles.row}>
          <div className={styles.field}>
            <label htmlFor="vm-disk">{t("vms.disk")}</label>
            <input id="vm-disk" type="number" min={1} max={4096} value={disk}
                   onChange={(e) => setDisk(Number(e.target.value))} required />
            <span className={styles.muted}>{t("vms.diskHint")}</span>
          </div>
          {extraDisks.map((size, i) => (
            <div className={styles.field} key={i}>
              <label htmlFor={`vm-extra-${i}`}>{t("vms.extraDisk", { n: i + 2 })}</label>
              <div className={styles.row}>
                <input id={`vm-extra-${i}`} type="number" min={1} max={4096} value={size}
                       onChange={(e) => setExtraDisks(extraDisks.map((s, j) => (j === i ? Number(e.target.value) : s)))} />
                <button type="button" className={styles.secondary} onClick={() => setExtraDisks(extraDisks.filter((_, j) => j !== i))}>
                  {t("vms.removeDisk")}
                </button>
              </div>
            </div>
          ))}
        </div>
        <div className={styles.row}>
          <button type="button" className={styles.secondary} disabled={extraDisks.length >= 3}
                  onClick={() => setExtraDisks([...extraDisks, 50])}>
            {t("vms.addDisk")}
          </button>
        </div>
        <div className={styles.field}>
          <label htmlFor="vm-iso">{t("vms.iso")}</label>
          <select id="vm-iso" value={iso} onChange={(e) => setISO(e.target.value)}>
            <option value="">{t("vms.noIso")}</option>
            {isos.map((image) => (
              <option key={image.name} value={image.name}>{image.name} ({fmtMiB(Number(image.sizeBytes) / (1024 * 1024))})</option>
            ))}
          </select>
          {isos.length === 0 && <span className={styles.muted}>{t("vms.isoHint")}</span>}
        </div>
        <label className={styles.muted}>
          <input type="checkbox" checked={start} onChange={(e) => setStart(e.target.checked)} />
          {t("vms.startNow")}
        </label>
        <div className={styles.row}>
          <button className={styles.button} type="submit" disabled={!host.data?.available || busy === "create"}>
            {busy === "create" ? t("vms.creating") : t("vms.create")}
          </button>
        </div>
      </form>

      {consoleSession && (
        <Suspense fallback={null}>
          <VMConsole vm={consoleSession.vm} id={consoleSession.id} onClose={() => setConsoleSession(null)} />
        </Suspense>
      )}
    </section>
  );
}
