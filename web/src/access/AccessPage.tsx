import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { StepUpProvider, useStepUp } from "../auth/StepUp";
import { useT } from "../i18n";
import {
  ApiError, addAccessGroupMember, createAccessGroup, createUser, deleteAccessGroup, deleteAccessRule, deleteLinuxAccount,
  deleteUser, getAccess, listUsers, removeAccessGroupMember, resetUserPassword, setAccessModules, setAccessRule, setAccessTags,
  updateUser,
  type AccessGroup, type AccessLevel, type AccessRule,
} from "../lib/api";
import { Skeleton } from "../components/Skeleton";
import { LoadError } from "../components/LoadError";
import styles from "../pages/Page.module.css";

/** Access management (docs/modules/access.md): Yubeos groups and the permissions an administrator grants per root and
 *  per folder. Memberships and rules are stored by yubeosd and enforced on every file request. */
export function AccessPage() {
  return (
    <StepUpProvider>
      <AccessInner />
    </StepUpProvider>
  );
}

const RULE_LEVELS: AccessLevel[] = ["view", "read", "write"];

function AccessInner() {
  const t = useT();
  const run = useStepUp();
  const qc = useQueryClient();
  const access = useQuery({ queryKey: ["access"], queryFn: ({ signal }) => getAccess(signal) });
  const accounts = useQuery({ queryKey: ["users"], queryFn: ({ signal }) => listUsers(signal) });

  const [groupName, setGroupName] = useState("");
  const [groupDescription, setGroupDescription] = useState("");
  const [picked, setPicked] = useState<Record<string, string>>({});
  const [rootChoice, setRoot] = useState("");
  const [folder, setFolder] = useState("");
  const [kind, setKind] = useState<"user" | "group">("user");
  const [subjectChoice, setSubject] = useState("");
  const [level, setLevel] = useState<AccessLevel>("read");
  const [modKind, setModKind] = useState<"user" | "group">("group");
  const [modSubjectChoice, setModSubject] = useState("");
  const [modEdit, setModEdit] = useState<{ key: string; denied?: string[]; tags?: string }>({ key: "" });
  const [newUser, setNewUser] = useState({ username: "", password: "", role: "user", linuxUser: "", createLinux: false });
  const [pwTarget, setPwTarget] = useState("");
  const [pwValue, setPwValue] = useState("");
  const [mapTo, setMapTo] = useState<Record<string, string>>({});
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => { document.title = `${t("access.title")} · Yubeos`; }, [t]);
  // Defaults come from the loaded overview: they are derived on render, never written to state from an effect.
  const root = rootChoice || access.data?.roots[0]?.path || "";
  const subjectsOf = (k: "user" | "group"): string[] =>
    k === "user" ? access.data?.users.map((u) => u.username) ?? [] : access.data?.groups.map((g) => g.name) ?? [];
  const subjectOptions = subjectsOf(kind);
  const subject = subjectOptions.includes(subjectChoice) ? subjectChoice : subjectOptions[0] ?? "";
  const modSubjectOptions = subjectsOf(modKind);
  const modSubject = modSubjectOptions.includes(modSubjectChoice) ? modSubjectChoice : modSubjectOptions[0] ?? "";
  // The module editor starts from what the server stores for that subject; edits live under that key.
  const modKey = `${modKind}:${modSubject}`;
  const seededDenied = access.data && modSubject
    ? access.data.denials.filter((d) => d.subjectKind === modKind && d.subject === modSubject).map((d) => d.module)
    : [];
  const seedTags = access.data?.tags.find((x) => x.subjectKind === modKind && x.subject === modSubject)?.tags ?? [];
  const denied = modEdit.key === modKey && modEdit.denied ? modEdit.denied : seededDenied;
  const tagText = modEdit.key === modKey && modEdit.tags !== undefined ? modEdit.tags : seedTags.join(", ");
  const setDenied = (next: string[]) => setModEdit((cur) => ({ ...(cur.key === modKey ? cur : { key: modKey }), denied: next }));
  const setTagText = (value: string) => setModEdit((cur) => ({ ...(cur.key === modKey ? cur : { key: modKey }), tags: value }));

  const act = async (action: () => Promise<unknown>) => {
    setBusy(true); setError(""); setNotice("");
    try {
      await run(action);
      await qc.invalidateQueries({ queryKey: ["access"] });
      setNotice(t("access.saved"));
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("access.actionFailed"));
    } finally {
      setBusy(false);
    }
  };

  const levelLabel = (l: AccessLevel): string => {
    switch (l) {
      case "write": return t("access.levelWrite");
      case "read": return t("access.levelRead");
      case "view": return t("access.levelView");
      default: return t("access.levelNone");
    }
  };

  const createGroup = () => {
    if (!groupName) return;
    void act(async () => {
      await createAccessGroup(groupName, groupDescription);
      setGroupName(""); setGroupDescription("");
    });
  };

  const removeGroup = (g: AccessGroup) => {
    if (!window.confirm(t("access.deleteGroupConfirm", { name: g.name }))) return;
    void act(() => deleteAccessGroup(g.name));
  };

  const addMember = (g: AccessGroup) => {
    const user = picked[g.name];
    if (!user) return;
    void act(async () => {
      await addAccessGroupMember(g.name, user);
      setPicked({ ...picked, [g.name]: "" });
    });
  };

  const addRule = () => {
    void act(() => setAccessRule({ root, path: folder, subjectKind: kind, subject, level }));
  };

  const removeRule = (r: AccessRule) => {
    void act(() => deleteAccessRule(r.id));
  };

  const saveModules = () => {
    if (!modSubject) return;
    void act(async () => {
      await setAccessModules(modKind, modSubject, denied);
      await setAccessTags(modKind, modSubject, tagText.split(",").map((s) => s.trim()).filter(Boolean));
    });
  };

  // Account changes touch both queries: the account list and the access overview (which lists the same accounts).
  const actUser = async (action: () => Promise<unknown>) => {
    setBusy(true); setError(""); setNotice("");
    try {
      await run(action);
      await Promise.all([qc.invalidateQueries({ queryKey: ["access"] }), qc.invalidateQueries({ queryKey: ["users"] })]);
      setNotice(t("access.saved"));
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t("access.actionFailed"));
    } finally {
      setBusy(false);
    }
  };

  const createAccount = () => {
    if (!newUser.username || !newUser.password) return;
    void actUser(async () => {
      await createUser({ username: newUser.username, password: newUser.password,
        role: newUser.role as "admin" | "user", linuxUser: newUser.linuxUser || undefined,
        createLinux: newUser.createLinux || undefined });
      setNewUser({ username: "", password: "", role: "user", linuxUser: "", createLinux: false });
    });
  };

  const removeAccount = (name: string) => {
    if (!window.confirm(t("access.deleteAccountConfirm", { name }))) return;
    void actUser(() => deleteUser(name));
  };

  const savePassword = () => {
    if (!pwTarget || pwValue.length < 12) return;
    void actUser(async () => {
      await resetUserPassword(pwTarget, pwValue);
      setPwTarget(""); setPwValue("");
    });
  };

  const data = access.data;
  const rootLabel = (path: string): string => {
    const found = data?.roots.find((r) => r.path === path);
    return found ? `${found.label} (${found.path})` : path;
  };

  return (
    <section className={styles.page}>
      <h1>{t("access.title")}</h1>
      <p className={styles.hint}>{t("access.intro")}</p>
      <p className={styles.notice}>{t("access.adminNote")}</p>

      {error && <p className={styles.error} role="alert">{error}</p>}
      {notice && <p className={styles.success} role="status">{notice}</p>}
      {access.isError && <LoadError message={t("access.loadFailed")} onRetry={() => void access.refetch()} />}
      {access.isPending && <div className={styles.card} aria-busy="true"><Skeleton lines={6} label={t("access.loading")} /></div>}

      {data && (
        <>
          <div className={styles.card}>
            <h2>{t("access.groups")}</h2>
            <p className={styles.hint}>{t("access.groupsHint")}</p>
            <ul className={styles.list}>
              {data.groups.length === 0 && <li className={styles.muted}>{t("access.noGroups")}</li>}
              {data.groups.map((g) => (
                <li key={g.name} className={styles.item}>
                  <div className={styles.grow}>
                    <strong>{g.name}</strong>
                    {g.description && <span className={styles.muted}>{g.description}</span>}
                    <span className={styles.row}>
                      {g.members.length === 0 && <span className={styles.muted}>{t("access.noMembers")}</span>}
                      {g.members.map((m) => (
                        <span key={m} className={styles.pill}>
                          {m}{" "}
                          <button className={styles.link} disabled={busy}
                            aria-label={`${t("access.removeMember")}: ${m}`}
                            onClick={() => void act(() => removeAccessGroupMember(g.name, m))}>×</button>
                        </span>
                      ))}
                    </span>
                  </div>
                  <select aria-label={`${t("access.addMember")} — ${g.name}`} value={picked[g.name] ?? ""}
                    onChange={(e) => setPicked({ ...picked, [g.name]: e.target.value })}>
                    <option value="">{t("access.addMember")}…</option>
                    {data.users.filter((u) => !g.members.includes(u.username)).map((u) => (
                      <option key={u.username} value={u.username}>{u.username}</option>
                    ))}
                  </select>
                  <button className={styles.secondary} disabled={busy || !picked[g.name]} onClick={() => addMember(g)}>
                    {t("access.add")}
                  </button>
                  <button className={styles.danger} disabled={busy} onClick={() => removeGroup(g)}>{t("access.delete")}</button>
                </li>
              ))}
            </ul>
            <div className={styles.row}>
              <label>{t("access.groupName")}
                <input value={groupName} maxLength={32} onChange={(e) => setGroupName(e.target.value)} placeholder="famiglia" />
              </label>
              <label>{t("access.groupDescription")}
                <input value={groupDescription} maxLength={200} onChange={(e) => setGroupDescription(e.target.value)} />
              </label>
              <button className={styles.button} disabled={busy || !groupName} onClick={createGroup}>{t("access.createGroup")}</button>
            </div>
          </div>

          <div className={styles.card}>
            <h2>{t("access.rules")}</h2>
            <p className={styles.hint}>{t("access.rulesHint")}</p>
            {data.rules.length === 0
              ? <p className={styles.muted}>{t("access.noRules")}</p>
              : (
                <table className={styles.table}>
                  <thead>
                    <tr>
                      <th>{t("access.root")}</th>
                      <th>{t("access.folder")}</th>
                      <th>{t("access.subject")}</th>
                      <th>{t("access.level")}</th>
                      <th aria-label={t("access.actions")} />
                    </tr>
                  </thead>
                  <tbody>
                    {data.rules.map((r) => (
                      <tr key={r.id}>
                        <td>{rootLabel(r.root)}</td>
                        <td>{r.path || t("access.wholeRoot")}</td>
                        <td>{r.subjectKind === "group" ? `@${r.subject}` : r.subject}</td>
                        <td><span className={`${styles.pill} ${r.level === "write" ? styles.ok : ""}`}>{levelLabel(r.level)}</span></td>
                        <td>
                          <button className={styles.link} disabled={busy} onClick={() => removeRule(r)}>{t("access.delete")}</button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            <div className={styles.panel}>
              <div className={styles.row}>
                <label>{t("access.root")}
                  <select value={root} onChange={(e) => setRoot(e.target.value)}>
                    {data.roots.map((r) => <option key={r.id} value={r.path}>{r.label} ({r.path})</option>)}
                  </select>
                </label>
                <label>{t("access.folder")}
                  <input value={folder} onChange={(e) => setFolder(e.target.value)} placeholder="Films/2025" spellCheck={false} />
                </label>
              </div>
              <p className={styles.muted}>{t("access.folderHint")}</p>
              <div className={styles.row}>
                <label>{t("access.subjectKind")}
                  <select value={kind} onChange={(e) => setKind(e.target.value as "user" | "group")}>
                    <option value="user">{t("access.user")}</option>
                    <option value="group">{t("access.group")}</option>
                  </select>
                </label>
                <label>{t("access.subject")}
                  <select value={subject} onChange={(e) => setSubject(e.target.value)}>
                    {subjectOptions.length === 0 && <option value="">{t("access.noSubjects")}</option>}
                    {subjectOptions.map((s) => <option key={s} value={s}>{s}</option>)}
                  </select>
                </label>
                <label>{t("access.level")}
                  <select value={level} onChange={(e) => setLevel(e.target.value as AccessLevel)}>
                    {RULE_LEVELS.map((l) => <option key={l} value={l}>{levelLabel(l)}</option>)}
                  </select>
                </label>
                <button className={styles.button} disabled={busy || !root || !subject} onClick={addRule}>{t("access.addRule")}</button>
              </div>
            </div>
          </div>

          <div className={styles.card}>
            <h2>{t("access.accounts")}</h2>
            <p className={styles.hint}>{t("access.accountsHint")}</p>
            <div className={styles.row}>
              <label>{t("access.username")}
                <input value={newUser.username} spellCheck={false} placeholder="pluto"
                  onChange={(e) => setNewUser({ ...newUser, username: e.target.value.toLowerCase() })} />
              </label>
              <label>{t("access.password")}
                <input type="password" autoComplete="new-password" value={newUser.password}
                  onChange={(e) => setNewUser({ ...newUser, password: e.target.value })} />
              </label>
              <label>{t("access.role")}
                <select value={newUser.role} onChange={(e) => setNewUser({ ...newUser, role: e.target.value })}>
                  <option value="user">{t("access.roleUser")}</option>
                  <option value="admin">{t("access.roleAdmin")}</option>
                </select>
              </label>
              <label>{t("access.linuxUser")}
                <input value={newUser.linuxUser} spellCheck={false} placeholder="(optional)" disabled={newUser.createLinux}
                  onChange={(e) => setNewUser({ ...newUser, linuxUser: e.target.value })} />
              </label>
              <label className={`${styles.pill} ${styles.pillToggle}`}>
                <input type="checkbox" checked={newUser.createLinux}
                  onChange={(e) => setNewUser({ ...newUser, createLinux: e.target.checked, linuxUser: e.target.checked ? "" : newUser.linuxUser })} />
                {" "}{t("access.createLinux")}
              </label>
              <button className={styles.button} disabled={busy || !newUser.username || !newUser.password} onClick={createAccount}>
                {t("access.createAccount")}
              </button>
            </div>
            <p className={styles.muted}>{t("access.createLinuxHint")}</p>
            <ul className={styles.list}>
              {(accounts.data?.items ?? []).map((a) => (
                <li key={a.username} className={styles.item}>
                  <div className={styles.grow}>
                    <strong>{a.username}</strong>
                    <span className={styles.muted}>
                      {a.source === "yubeos" ? t("access.sourceYubeos") : t("access.sourceLinux")}
                      {a.linuxUser ? ` · linux:${a.linuxUser}` : ` · ${t("access.noLinuxUser")}`}
                      {a.has2fa ? " · 2FA" : ""}
                    </span>
                    <span className={styles.row}>
                      {(a.groups ?? []).map((g) => <span key={g} className={styles.pill}>{g}</span>)}
                      <span className={styles.muted}>{a.enabled ? "" : t("access.disabled")}</span>
                      {(a.unresolvedGroups?.length ?? 0) > 0 && (
                        <span className={`${styles.pill} ${styles.warn}`} title={t("access.linuxGroupsUnresolvedHint")}>
                          {t("access.linuxGroupsUnresolved", { ids: (a.unresolvedGroups ?? []).join(", ") })}
                        </span>
                      )}
                      {a.linuxRoleMismatch && (
                        <span className={`${styles.pill} ${styles.warn}`} title={t("access.linuxRoleMismatchHint")}>
                          {t("access.linuxRoleMismatch")}
                        </span>
                      )}
                    </span>
                  </div>
                  <select value={a.role} disabled={busy} aria-label={t("access.role")}
                    onChange={(e) => void actUser(() => updateUser(a.username, { role: e.target.value as "admin" | "user" }))}>
                    <option value="user">{t("access.roleUser")}</option>
                    <option value="admin">{t("access.roleAdmin")}</option>
                  </select>
                  <button className={styles.link} disabled={busy} onClick={() => void actUser(() => updateUser(a.username, { enabled: !a.enabled }))}>
                    {a.enabled ? t("access.disable") : t("access.enable")}
                  </button>
                  {a.source === "yubeos" && (
                    <button className={styles.link} disabled={busy} onClick={() => setPwTarget(pwTarget === a.username ? "" : a.username)}>
                      {t("access.setPassword")}
                    </button>
                  )}
                  {a.linuxRoleMismatch && (
                    <button className={styles.link} disabled={busy}
                      onClick={() => void actUser(() => updateUser(a.username, { role: a.role }))}>
                      {t("access.alignLinuxGroup")}
                    </button>
                  )}
                  {!a.linuxUser && (
                    <button className={styles.link} disabled={busy}
                      onClick={() => void actUser(() => updateUser(a.username, { createLinux: true }))}>
                      {t("access.createLinuxAccount")}
                    </button>
                  )}
                  <button className={styles.link} disabled={busy} onClick={() => removeAccount(a.username)}>
                    {t("access.deleteAccount")}
                  </button>
                </li>
              ))}
            </ul>
            {pwTarget && (
              <div className={styles.row}>
                <label>{t("access.passwordFor", { name: pwTarget })}
                  <input type="password" autoComplete="new-password" value={pwValue} onChange={(e) => setPwValue(e.target.value)} />
                </label>
                <button className={styles.button} disabled={busy || pwValue.length < 12} onClick={savePassword}>
                  {t("access.savePassword")}
                </button>
              </div>
            )}
          </div>

          <div className={styles.card}>
            <h2>{t("access.orphanLinux")}</h2>
            <p className={styles.hint}>{t("access.orphanLinuxHint")}</p>
            {(accounts.data?.unmappedLinux ?? []).length === 0
              ? <p className={styles.muted}>{t("access.noOrphanLinux")}</p>
              : (
                <ul className={styles.list}>
                  {(accounts.data?.unmappedLinux ?? []).map((name) => (
                    <li key={name} className={styles.item}>
                      <div className={styles.grow}><strong>{name}</strong></div>
                      <select aria-label={`${t("access.map")} — ${name}`} value={mapTo[name] ?? ""}
                        onChange={(e) => setMapTo({ ...mapTo, [name]: e.target.value })}>
                        <option value="">{t("access.mapTo")}…</option>
                        {(accounts.data?.items ?? []).filter((a) => !a.linuxUser).map((a) => (
                          <option key={a.username} value={a.username}>{a.username}</option>
                        ))}
                      </select>
                      <button className={styles.secondary} disabled={busy || !mapTo[name]}
                        onClick={() => {
                          const target = mapTo[name];
                          if (!target) return;
                          void actUser(async () => {
                            await updateUser(target, { linuxUser: name });
                            setMapTo({ ...mapTo, [name]: "" });
                          });
                        }}>
                        {t("access.map")}
                      </button>
                      <button className={styles.danger} disabled={busy}
                        onClick={() => {
                          if (!window.confirm(t("access.deleteLinuxConfirm", { name }))) return;
                          void actUser(() => deleteLinuxAccount(name));
                        }}>
                        {t("access.deleteLinux")}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
          </div>

          <div className={styles.card}>
            <h2>{t("access.modules")}</h2>
            <p className={styles.hint}>{t("access.modulesHint")}</p>
            <div className={styles.row}>
              <label>{t("access.subjectKind")}
                <select value={modKind} onChange={(e) => setModKind(e.target.value as "user" | "group")}>
                  <option value="group">{t("access.group")}</option>
                  <option value="user">{t("access.user")}</option>
                </select>
              </label>
              <label>{t("access.subject")}
                <select value={modSubject} onChange={(e) => setModSubject(e.target.value)}>
                  {(modKind === "user" ? data.users.map((u) => u.username) : data.groups.map((g) => g.name)).map((s) => (
                    <option key={s} value={s}>{s}</option>
                  ))}
                </select>
              </label>
            </div>
            <div className={styles.row}>
              {data.modules.map((m) => (
                <label key={m} className={`${styles.pill} ${styles.pillToggle}`}>
                  <input type="checkbox" checked={!denied.includes(m)} disabled={busy}
                    onChange={(e) => setDenied(e.target.checked ? denied.filter((x) => x !== m) : [...denied, m])} />
                  {" "}{m}
                </label>
              ))}
            </div>
            <label>{t("access.tagsField")}
              <input value={tagText} onChange={(e) => setTagText(e.target.value)} placeholder="noVm, noPool1" spellCheck={false} />
            </label>
            <p className={styles.muted}>{t("access.tagsHint")}</p>
            <p className={styles.muted}>{t("access.deniedNote")}</p>
            <button className={styles.button} disabled={busy || !modSubject} onClick={saveModules}>{t("access.saveModules")}</button>
          </div>

          <div className={styles.card}>
            <h2>{t("access.users")}</h2>
            <p className={styles.hint}>{t("access.usersHint")}</p>
            {data.users.length === 0
              ? <p className={styles.muted}>{t("access.noUsers")}</p>
              : (
                <ul className={styles.list}>
                  {data.users.map((u) => (
                    <li key={u.username} className={styles.item}>
                      <span className={styles.grow}>
                        <strong>{u.username}</strong>
                        <span className={styles.muted}>{u.role}</span>
                      </span>
                      <span className={styles.row}>
                        {u.groups.length === 0
                          ? <span className={styles.muted}>{t("access.noGroupsFor")}</span>
                          : u.groups.map((g) => <span key={g} className={styles.pill}>@{g}</span>)}
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            <p className={styles.muted}>{t("access.sharesNote")}</p>
          </div>
        </>
      )}
    </section>
  );
}
