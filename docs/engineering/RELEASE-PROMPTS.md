# Prompt operativi per chiudere la 1.0

Questo file raccoglie un prompt per ogni blocco di lavoro ancora aperto. Ogni prompt è autosufficiente: dice **cosa**
fare, **dove** (file e package), **quando** (prerequisiti e ordine), **perché** (il gate o il debito che chiude) e
**come verificare** (comandi e criteri di accettazione).

È un documento di lavoro interno, in italiano. La fonte di verità resta la documentazione in inglese:
[RELEASE](../RELEASE.md), [ROADMAP](../ROADMAP.md), [TECH-DEBT](TECH-DEBT.md), [SECURITY](../SECURITY.md).

## Come usarlo

1. Prepara il laboratorio con il **Blocco 0**. Senza systemd, ZFS, Samba, Docker, libvirt e AppArmor reali, 27 delle
   36 caselle di [RELEASE](../RELEASE.md) non si possono chiudere.
2. Incolla il **prefisso comune** e poi **un solo blocco** per sessione. Un blocco = un branch = un commit (o pochi).
3. Esegui i blocchi nell'ordine della tabella. I blocchi 3–9 possono andare in parallelo dopo il 2; il 12 è l'ultimo.
4. Alla fine di ogni blocco, aggiorna le caselle di [RELEASE](../RELEASE.md) con data e output citato. Una casella
   senza output non è chiusa.

## Prefisso comune (incollalo prima di ogni blocco)

```text
Sei un maintainer del repository Yubeos (Go 1.26 + React/TypeScript, packaging .deb, systemd, AppArmor, ZFS,
Samba, Docker, libvirt). Lavora su un branch dedicato e non pushare tag.

Prima di toccare il codice leggi: CONTRIBUTING.md, docs/engineering/CODE-REVIEW.md, docs/TESTING.md,
docs/RELEASE.md, docs/engineering/TECH-DEBT.md e il documento del modulo interessato sotto docs/modules/.

Regole non negoziabili:
- Contract first: se aggiungi o cambi un endpoint, aggiorna prima api/openapi.yaml e rigenera il client con
  `make gen`; nessuna modifica all'OpenAPI senza un endpoint o un campo nuovo.
- Ogni stringa UI nuova va in en e it (web/src/i18n o equivalente già usato dal progetto).
- Ogni comportamento nuovo o corretto ha un test nella stessa PR. Un test che non può girare in locale va
  dichiarato come tale, non finto.
- Aggiorna nella stessa PR: docs/RELEASE.md (casella + data + output), docs/engineering/TECH-DEBT.md (chiudi o
  ri-scora il TD), CHANGELOG.md se il comportamento cambia per l'utente, e il doc del modulo.
- Verifica prima di dire che è fatto: `make lint`, `make test`, `make build` (e `make deb` se tocchi il packaging).
  Riporta l'exit code e le righe rilevanti dell'output.
- Non dichiarare verde ciò che non hai eseguito. Se un comando richiede root, systemd, ZFS o un browser, dillo e
  lascia la casella aperta.

Alla fine rispondi con: (1) tabella esito per esito, (2) comandi eseguiti con output citato, (3) file modificati,
(4) caselle di RELEASE aggiornate, (5) TD chiusi o ri-scorati, (6) messaggio di commit proposto. Non fare commit
di file generati o di segreti.
```

## Mappa dei blocchi

| # | Blocco | Chiude | Prerequisito | Dove si esegue | Sforzo |
|---|---|---|---|:-:|---|
| 0 | Laboratorio VM | sblocca 27 caselle | — | due VM (Ubuntu 24.04, Debian 13) | 1–2 g |
| 1 | Ciclo del pacchetto | RELEASE §1 (4 caselle) | 0 | VM | 1–2 g |
| 2 | Hardening delle unità | RELEASE §2 (7), TD-022 | 0, 1 | VM | 2–3 g |
| 3 | Auth e accesso remoto | RELEASE §3 P1, §5 (fresh install), TD-023 | 0, 2 | VM + browser | 2–4 g |
| 4 | Dashboard e soak | RELEASE §3 P2, §4, TD-031 | 0, 1 | VM | 1–2 g |
| 5 | Terminale, spike S-3 | RELEASE §3 P3, TD-033 | 0, 2 | VM | 3–5 g |
| 6 | File, due account | RELEASE §3 P4, TD-039, TD-042 | 0, 2 | VM | 2–4 g |
| 7 | Storage e condivisione | RELEASE §3 P5/P6, TD-038, S-4 | 0, 2 | VM | 3–5 g |
| 8 | Add-on e Repo-Papers | RELEASE §3 P7/P8, TD-006, TD-008 | 0, 2 | VM | 3–5 g |
| 9 | SMTP reale | RELEASE §5, TD-041 | 0, 1 | VM | 1 g |
| 10 | Qualità e copertura | TESTING §5, TD-020, TD-011, TD-043 | — | locale + CI | 3–5 g |
| 11 | Revisione di sicurezza | RELEASE §5, F-4, TD-001 | 2, 3, 6 | esterna | 3–5 g |
| 12 | Repository apt e tag | RELEASE §6, Item 13 | tutti | VM + GitHub | 3–5 g |
| 13 | Coerenza documentale e debito | contraddizioni, burn-down | continuo | locale | 2–3 g |
| 14 | Dopo la 1.0 (facoltativo) | lacune di prodotto | 12 | VM | — |

Totale indicativo: 6–8 settimane per una persona, in parallelo dove la tabella lo consente.

---

## Blocco 0 — Laboratorio VM

**Perché.** Il sandbox di build non ha systemd, ZFS, Samba, Docker, libvirt né AppArmor. Ogni casella di
[RELEASE](../RELEASE.md) §1–§4 e i TD-007, TD-022, TD-031, TD-033, TD-038, TD-039, TD-040, TD-041 restano aperti
finché non esiste un host reale con quegli strumenti. Senza questo blocco gli altri non producono evidenza.

**Quando.** Prima di tutto. Una VM per distribuzione, con uno snapshot pulito da ripristinare dopo ogni test
distruttivo (`dpkg -i`, `zpool destroy`, `apt-get purge`).

**Dove.** Due VM: Ubuntu 24.04 LTS e Debian 13, 4 vCPU, 8 GB RAM, 40 GB disco di sistema, due dischi da 2 GB per ZFS
(o immagini file-backed), rete con IP statico e hostname stabile (`yubeos-lab.local`), utente `lab` con sudo.

**Prompt.**

```text
Prepara un laboratorio di test per Yubeos su due VM: Ubuntu 24.04 LTS e Debian 13.

Passi:
1. Verifica la base: `lsb_release -a`, `uname -r`, `systemctl --version`, `systemd-detect-virt`.
2. Installa i prerequisiti con apt:
   zfsutils-linux, samba, samba-common-bin, nfs-kernel-server, docker.io, docker-compose-v2,
   libvirt-daemon-system, qemu-kvm, libvirt-clients, apparmor, apparmor-utils, postfix, swaks,
   curl, jq, git, make, python3, python3-jsonschema, python3-yaml.
   Per Playwright: libnss3, libgbm1, libasound2t64, libxkbcommon0, libatk-bridge2.0-0, libcups2.
3. Verifica che ogni servizio parta: `systemctl is-active --quiet zfs-zed docker libvirtd apparmor nfs-server smbd`,
   `aa-status`, `zfs version`, `docker compose version`, `virsh version`, `testparm -s`.
4. Crea due account Linux di test: `alice` e `bob`, gruppo `yubeos-lab`, home in /home. Crea /srv/lab/shared
   (group yubeos-lab, 2770) e /srv/lab/alice (0700).
5. Crea un pool ZFS su immagini file-backed per non dipendere da dischi fisici:
   `truncate -s 2G /var/tmp/d1.img /var/tmp/d2.img` e `zpool create tank mirror /var/tmp/d1.img /var/tmp/d2.img`.
   Verifica `zpool status tank` e `zfs list`.
6. Crea una share Samba di prova e verifica con `smbclient //127.0.0.1/lab -U alice`.
7. Abilita AppArmor in enforce: `aa-status` deve elencare i profili caricati; `systemctl status apparmor`.
8. Installa Go 1.26 e Node 22+ (o la versione in go.mod / web/package.json), poi `make deps`.
9. Fai uno snapshot "clean" di ogni VM e annota il nome. Da qui in poi, ogni test distruttivo parte dallo snapshot.
10. Scrivi un piccolo `scripts/lab-check.sh` che stampa versione e stato di ogni prerequisito e termina non-zero se
    ne manca uno. Non inventare controlli che non puoi eseguire.

Criterio di accettazione: `scripts/lab-check.sh` esce 0 su entrambe le VM e l'output è allegato al report. Se un
prerequisito non è installabile (per esempio libvirt senza /dev/kvm), scrivilo e indica quale blocco ne dipende.
```

---

## Blocco 1 — Ciclo del pacchetto (install, upgrade, downgrade, purge)

**Perché.** [RELEASE](../RELEASE.md) §1 ha quattro caselle aperte: installazione pulita, upgrade da ogni
pre-release, downgrade con backup, purge. Il pacchetto è già costruito e ispezionato con `dpkg-deb`, ma nessuno lo ha
mai installato su un sistema vero. Un `.deb` che non si installa non è un rilascio.

**Quando.** Dopo il Blocco 0. Serve un `.deb` costruito dal commit corrente (`make deb`) e i `.deb` delle
pre-release precedenti (tag `v0.8.0` e precedenti).

**Dove.** `scripts/build-deb.sh`, `packaging/deb/` (maintainer script), `packaging/systemd/`, `packaging/sysusers.d/`,
`packaging/tmpfiles.d/`, `packaging/apparmor/`. Documentazione: [RELEASE](../RELEASE.md) §1,
[DEPLOYMENT](../DEPLOYMENT.md).

**Prompt.**

```text
Verifica e correggi il ciclo di vita del pacchetto .deb di Yubeos su Ubuntu 24.04 e Debian 13.

Preparazione:
- `make deb` e annota nome, dimensione e `dpkg-deb --info` / `--contents`.
- Recupera i .deb delle pre-release precedenti dai tag (git checkout del tag, `make deb`) e conservali.

Test da eseguire su OGNI distribuzione, partendo dallo snapshot pulito:
1. Installazione pulita: `sudo dpkg -i dist/yubeos_<ver>_amd64.deb`; se mancano dipendenze, `sudo apt-get -f install`.
   Poi `systemctl status yubeosd yubeos-priv yubeos-userd --no-pager`, `journalctl -u yubeosd -b --no-pager`,
   `yubeosctl doctor`. Apri https://<host>:8443 e completa il setup con il link stampato da `yubeosctl user add`.
2. Upgrade: installa il .deb della pre-release precedente, crea un account, una share e un alias; poi installa il
   nuovo .deb con `dpkg -i`. Verifica che servizio, account, share e alias sopravvivano, che `yubeosctl doctor` sia
   pulito e che la migrazione del DB sia avvenuta (`yubeosctl doctor` mostra schema corrente).
3. Downgrade: prima dell'upgrade esegui `yubeosctl backup --out /root/pre-upgrade.tar.gz` e conserva il .deb vecchio.
   Dopo l'upgrade reinstalla il vecchio con `sudo apt-get install yubeos=<versione-precedente>`, ferma il servizio,
   ripristina con `yubeosctl restore /root/pre-upgrade.tar.gz --force`, riavvia e verifica login e dati.
   Annota i passi manuali esatti: le migrazioni sono forward-only.
4. Purge: `sudo apt-get purge yubeos`. Verifica che unit, sysusers, tmpfiles, profili AppArmor e config siano rimossi;
   che /var/lib/yubeos e /var/lib/yubeos-priv siano cancellati; che /var/lib/yubeos-userd (home degli account reali)
   sia conservato di proposito. Verifica con `dpkg -l yubeos`, `systemctl list-unit-files | grep yubeos`,
   `ls -la /var/lib | grep yubeos`, `getent passwd | grep yubeos`.
5. Se un passo fallisce, correggi la causa nel packaging (maintainer script in packaging/deb, unit, percorsi) e
   ricostruisci il .deb. Non aggirare il problema a mano sulla VM: il fix deve stare nel repository.

Criterio di accettazione: le quattro caselle di docs/RELEASE.md §1 sono spuntate con data e output citato su entrambe
le distribuzioni. Ogni deviazione (per esempio un file rimasto dopo il purge) è corretta nel packaging o elencata
come limitazione nota con il motivo.
```

---

## Blocco 2 — Hardening delle unità (systemd, capability, AppArmor, permessi)

**Perché.** [RELEASE](../RELEASE.md) §2 e TD-022: le unit sono scritte ma mai verificate sotto systemd reale. Un
`SystemCallFilter` troppo stretto rompe PTY, ZFS o Docker; uno troppo largo annulla l'hardening. Le capability e i
profili AppArmor devono corrispondere a ciò che i processi fanno davvero.

**Quando.** Dopo i blocchi 0 e 1, perché serve il pacchetto installato.

**Dove.** `packaging/systemd/yubeosd.service`, `packaging/systemd/yubeos-priv.service`,
`packaging/systemd/yubeos-userd.service`, `packaging/apparmor/usr.libexec.yubeos.yubeos-priv`,
`packaging/apparmor/usr.libexec.yubeos.yubeos-userd`, `docs/SECURITY.md` §4.4, TD-022.

**Prompt.**

```text
Valida l'hardening delle tre unit systemd di Yubeos su un host reale (Ubuntu 24.04 e Debian 13) e correggi ciò che
non regge.

1. Sintassi: `systemd-analyze verify "$(systemctl show -p FragmentPath --value yubeosd.service)"` e lo stesso per
   yubeos-priv e yubeos-userd. Zero warning.
2. Punteggio: `systemd-analyze security yubeosd.service --no-pager`, idem per le altre due. Registra i punteggi di
   esposizione e le direttive che li abbassano. Non inseguire il punteggio: spiega ogni deroga necessaria.
3. Capability effettive: `getpcaps $(pidof yubeos-priv) $(pidof yubeos-userd) $(pidof yubeosd)` e confronta con
   CapabilityBoundingSet delle unit. Rimuovi ciò che non serve; aggiungi solo ciò che un test dimostra necessario.
4. AppArmor: `aa-status` deve mostrare i profili in enforce. Dopo un login, una sessione terminale, un apply di una
   share e uno scrub, `dmesg | grep -i apparmor` e `journalctl -k -b` non devono contenere denial.
5. SystemCallFilter: prova le operazioni che la documentazione dichiara supportate — spawn PTY, `zfs create`/`scrub`,
   `testparm`, `exportfs -ra`, `docker compose up/down`, `useradd`/`usermod`/`userdel` via yubeos-userd.
   Se una fallisce per il filtro, correggi il filtro (non la feature) e ripeti.
6. Processo non privilegiato: `ps -o user,cmd -p $(pidof yubeosd)` deve mostrare `yubeos`; `sudo -u yubeos cat
   /var/lib/yubeos-priv/<file>` deve fallire con permission denied.
7. Permessi: i file di stato sensibili devono essere 0600 e il database 0640 con owner `yubeos`.
   Verifica con `stat -c '%a %U:%G %n'` sui percorsi in /var/lib/yubeos*.
8. Correggi unit e profili nel repository, ricostruisci il .deb, reinstalla e ripeti i passi 1–7.

Criterio di accettazione: le sette caselle di docs/RELEASE.md §2 sono spuntate con output; TD-022 è chiuso con i
punteggi registrati; docs/SECURITY.md §4.4 descrive esattamente le unit installate (nessuna deriva tra doc e file).
```

---

## Blocco 3 — Autenticazione e accesso remoto (P1, fresh install, TD-023)

**Perché.** È la fase più critica per la sicurezza e l'unica con una checklist di accettazione già scritta
([AUTHENTICATION](../AUTHENTICATION.md) §11, [REMOTE-ACCESS](../REMOTE-ACCESS.md) §9). La casella "fresh install"
di [RELEASE](../RELEASE.md) §5 richiede un'installazione nuova, non i test HTTP sul sandbox. TD-023 (epoch check
fail-open) è un rischio accettato che va deciso prima del tag.

**Quando.** Dopo il Blocco 2, su un'installazione pulita. Serve un browser con supporto WebAuthn e, per S-1, una
chiave hardware.

**Dove.** `internal/auth`, `internal/api`, `cmd/yubeosd`, `cmd/yubeosctl`, `test/e2e/auth-smoke.sh`,
`docs/AUTHENTICATION.md` §11, `docs/REMOTE-ACCESS.md` §9, TD-023, `docs/SECURITY.md`.

**Prompt.**

```text
Esegui l'accettazione di autenticazione e accesso remoto su un'installazione reale e chiudi i gap che trovi.

1. Parti da installazione pulita. Completa il setup con il link monouso: verifica che il secondo uso risponda 410/404,
   che la password rispetti la policy, che il link scada e che non compaia nei log.
2. Lockout e cool-down: sbaglia la password fino alla soglia per un account (soft lockout) e da un IP per l'IP ban;
   verifica i tempi, il messaggio generico e che l'account si sblocchi. Verifica il global cool-down configurato.
3. CSRF e Origin: una POST con `Origin` estraneo e una senza header `X-Yubeos-CSRF` devono rispondere 403 anche con
   cookie valido. Prova una GET con Origin estraneo e una WebSocket con Origin estraneo.
4. Step-up: ogni rotta distruttiva (pool destroy, snapshot rollback, add-on remove con dati, restore) deve rispondere
   403 senza finestra di step-up e passare dopo `POST /auth/stepup`. Un token API non deve mai soddisfare lo step-up.
5. Token API: con token `read`, una POST su /files deve rispondere 403; con `files`, le rotte /files/* passano e le
   altre no; con `admin`, il ruolo non supera quello del creatore. Verifica la scadenza e la revoca.
6. Fattori: registra una passkey e accedi su Chrome, Firefox e Safari; registra TOTP e verifica il replay (stesso
   codice due volte = rifiuto); usa un codice di recupero una volta sola; prova una chiave hardware.
7. Trusted device: checkbox al login, rotazione del token a ogni uso, riuso di un token vecchio = revoca e avviso.
8. Cambio hostname: una passkey registrata con un RP-ID non deve autenticare su un hostname diverso; documenta il
   comportamento e il messaggio mostrato.
9. S-1: misura il login Argon2id su una VM con 2 vCPU (target ≤ 300 ms) e riporta il tempo.
10. Accesso remoto: configura `exposure: remote` con un reverse proxy fidato, verifica HSTS, redirect :80, rifiuto
    del setup link in remoto, `yubeosctl doctor --remote`, `yubeosctl lockdown` e il fail2ban filter.
11. TD-023: oggi l'epoch check fallisce aperto quando l'helper non risponde. Implementa il fail-closed per le origini
    remote (e mantieni il fail-open solo per localhost), con test che simulano l'helper irraggiungibile. Aggiorna
    docs/SECURITY.md §11 e il TD.
12. Aggiorna docs/AUTHENTICATION.md §11 e docs/REMOTE-ACCESS.md §9 con data e output di ogni voce.

Criterio di accettazione: tutte le voci delle due checklist sono spuntate o esplicitamente rinviate con motivo;
docs/RELEASE.md §3 P1 e §5 "fresh install" sono chiuse; TD-023 è chiuso o ri-scorato con la decisione scritta.
```

---

## Blocco 4 — Dashboard, metriche e soak

**Perché.** [RELEASE](../RELEASE.md) §4 e TD-031: nessun soak è mai stato eseguito su hardware reale. Il criterio
(p95 < 300 ms, crescita RSS < 10 %, fd che tornano al baseline, un'ora con dashboard e due terminali senza WS perse)
non si può misurare sul sandbox. `scripts/soak.sh` copre solo il percorso HTTP di lettura: la parte WebSocket e i
goroutine vanno verificate a mano o aggiunte allo script.

**Quando.** Dopo il Blocco 1, con il servizio reale e almeno una dashboard aperta.

**Dove.** `scripts/soak.sh`, `internal/metrics`, `cmd/yubeosd`, `docs/modules/dashboard.md` §6, TD-031.

**Prompt.**

```text
Esegui il carico e il soak di Yubeos su hardware reale e registra i numeri.

1. Avvia il servizio reale (`systemctl start yubeosd`), accedi e prendi il cookie di sessione dal browser.
2. Baseline: `pid=$(pidof yubeosd)`, poi `awk '/VmRSS/{print $2}' /proc/$pid/status` e `ls /proc/$pid/fd | wc -l`.
3. Carico breve: `SOAK_COOKIE='<cookie>' SOAK_SECONDS=600 make soak`. Annota p50/p95/p99, errori, RSS e fd.
   Criterio: zero risposte non-200, p95 < 300 ms, RSS a fine run < +10 %, fd tornati al baseline dopo lo stop.
4. Correggi ciò che il run misura: se il p95 supera il budget, profila con `go test -bench` o `pprof` e correggi la
   causa nel percorso di lettura (metrics o file listing). Non alzare il budget.
5. Soak di un'ora: dashboard aperta in un browser e due sessioni terminale attive, un upload loop leggero.
   Controlla ogni 10 minuti: connessioni `/ws/metrics` (DevTools), `journalctl -u yubeosd`, goroutine con una build
   di debug su `/debug/pprof/goroutine?debug=1`. Criterio: nessuna WS persa senza riconnessione, nessuna crescita
   monotona dei goroutine.
6. `scripts/soak.sh` non apre WebSocket e non campiona i goroutine: aggiungi un controllo opzionale (`SOAK_WS=1`) che
   apra `/ws/metrics`, conti i messaggi e verifichi la riconnessione, e un campionamento di RSS/fd/goroutine ogni
   minuto nel file di report. Mantieni lo script senza dipendenze nuove oltre a curl.
7. Confronta le metriche con la realtà: CPU/RAM da `top`/`free`, ARC da `arcstat`, rete da `ip -s link`, GPU da
   `nvidia-smi`, RAPL da `/sys/class/powercap`. Una metrica che non corrisponde è un bug, non un dettaglio.
8. Aggiorna docs/modules/dashboard.md §6 e docs/RELEASE.md §4 con data, comando e output. Chiudi TD-031.

Criterio di accettazione: i tre bullet di RELEASE §4 sono spuntati con numeri reali; lo script aggiornato è
committato; TD-031 è chiuso con i risultati citati.
```

---

## Blocco 5 — Terminale e spike S-3 (TD-033)

**Perché.** La 1.0 spedisce il fallback ADR-0014 dentro il sandbox del helper: `NoNewPrivileges=yes` e il profilo
AppArmor che nega `/home/**` impediscono `sudo` e la scrittura nella home. Non è un bug del terminale, è il modello di
processo sbagliato. Lo spike S-3 (`systemd-run --pty`) non è mai stato eseguito perché mancava systemd.

**Quando.** Dopo il Blocco 2. È il blocco con il rischio tecnico più alto: time-box di 2 giorni per lo spike, poi
decisione scritta.

**Dove.** `internal/pty`, `internal/privd/pty.go`, `internal/terminal`, `packaging/systemd/yubeos-priv.service`,
`packaging/apparmor/usr.libexec.yubeos.yubeos-priv`, ADR-0014, `docs/modules/terminal.md` §6, TD-033.

**Prompt.**

```text
Esegui lo spike S-3 e porta il terminale di Yubeos a un modello di processo che rispetti l'utente.

Spike (time-box 2 giorni):
1. Sull'host reale, avvia una shell come utente reale con
   `systemd-run --pty --uid=alice --gid=alice --slice=yubeos-user.slice --working-directory=/home/alice /bin/bash`
   e verifica: `loginctl list-sessions` mostra la sessione, `id` è alice, `sudo -v` funziona secondo la policy,
   si può scrivere in /home/alice, `echo $HOME` è corretto, `tty` risponde.
2. Ripeti con una PTY vera (non solo stdin): verifica il resize (`stty rows/cols`), i segnali (Ctrl-C, Ctrl-Z),
   la chiusura del master fd e che non restino unit transitorie orfane dopo il kill.
3. Ripeti da un processo figlio di `yubeos-priv` con il suo sandbox attuale. Annota esattamente cosa blocca
   (`NoNewPrivileges`, AppArmor, D-Bus, capability) e se il processo lanciato da systemd-run eredita il profilo
   AppArmor del helper o parte pulito. Se lo eredita, progetta la transizione di profilo o l'esenzione necessaria.
4. Confronta con il fallback attuale su: sudo, scrittura in home, rete, visibilità in loginctl, pulizia after crash.

Implementazione:
5. Se S-3 passa, aggiungi un percorso `systemd-run` in `internal/pty` e `pty.spawn`, selezionabile e con fallback
   automatico al metodo attuale se `systemd-run` non è disponibile. Non rimuovere il fallback nella stessa PR.
6. Se S-3 non passa, scrivi nell'ADR-0014 il motivo misurato e la conseguenza per la 1.0 (terminale senza sudo/home),
   poi fermati e riporta: non allargare il profilo AppArmor per far passare un test.
7. Aggiorna unit e profilo solo per ciò che il nuovo percorso richiede, con un test che dimostri il bisogno.
8. Test: vim, htop, tmux, top; 10 tab in parallelo; flood di output; resize; disconnessione a 10 s e a 40 min;
   kill della sessione; nessun processo orfano (`ps -ef | grep <utente>` dopo la chiusura).
9. Aggiorna docs/modules/terminal.md §6, ADR-0014, docs/SECURITY.md §4.4, TD-033 e RELEASE §3 P3.

Criterio di accettazione: sudo e scrittura in home funzionano dal terminale web su entrambe le distribuzioni, oppure
la limitazione è scritta, misurata e accettata nelle note di rilascio. TD-033 chiuso o ri-scorato con la decisione.
```

---

## Blocco 6 — File Explorer, due account e p95 (TD-039, TD-042)

**Perché.** Il worker per-utente è cablato (stage 3), ma il criterio di accettazione 1 di
[files](../modules/files.md) §5 — due account reali nello stesso root, con permessi decisi dal kernel — non è mai
stato eseguito. TD-042 resta aperto: il download ZIP legge ancora come `yubeos`. Inoltre S-2 chiede p95 < 300 ms su
10 000 voci.

**Quando.** Dopo il Blocco 2, con `alice` e `bob` reali.

**Dove.** `internal/files` (in particolare la funzione che costruisce lo ZIP: cerca `zip.NewWriter`),
`internal/fsworker`, `cmd/yubeos-fsworker`, `internal/privd/fsworker.go`, `internal/api/files_handlers.go`,
`docs/modules/files.md` §5–§6, TD-039, TD-042.

**Prompt.**

```text
Verifica l'isolamento per utente del File Explorer e chiudi TD-042.

1. Configura un root `files.roots` con gruppo `yubeos-lab` e mode `rw`, più un root `ro` e un root nascosto a bob.
2. Con alice: list, upload, mkdir, rename, delete, download, ZIP, view/save. Con bob: le stesse operazioni sullo
   stesso root. Verifica che il kernel decida: crea un file 0600 di alice e prova a leggerlo come bob dal Files
   (deve fallire con 403/404, non con un errore interno), poi verifica lo stesso da shell.
3. Verifica che una root nascosta risponda 404 identico a una root inesistente e che una root `ro` rifiuti le write
   con 403 prima di toccare il disco.
4. Verifica che ogni operazione passi dal worker: con `strace -f -p $(pidof yubeosd)` (o con un log temporaneo) non
   deve esserci una open() sui file dell'utente fatta dal processo yubeosd; il worker deve girare con l'uid reale.
   Controlla il riuso della sessione (1 minuto) e l'uscita per inattività (5 minuti).
5. TD-042: sposta anche `Archive` (download ZIP) sul worker. Il daemon non deve leggere il contenuto: per ogni membro
   chiedi `stat`/`open` al worker e streams i byte nel `zip.Writer`. Rifiuta link, device e FIFO come fa il percorso
   locale. Aggiungi test per: archivio con un file illeggibile, membro sparito tra stat e open, path con symlink.
6. SMB/NFS: monta lo stesso root via Samba e via NFS come alice e come bob e ripeti i controlli di lettura/scrittura.
   Le due viste devono concordare; se non concordano, il motivo va scritto nel doc del modulo.
7. Prestazioni: genera 10 000 file piccoli nel root, misura la list con `curl -w '%{time_total}'` su 20 richieste.
   Criterio S-2: p95 < 300 ms. Se manca, profila il worker e la paginazione, non alzare il criterio.
8. Aggiorna docs/modules/files.md §5–§6, TD-039, TD-042 e RELEASE §3 P4.

Criterio di accettazione: due account reali non vedono né modificano i file dell'altro, il ZIP passa dal worker,
p95 misurato e riportato. TD-039 e TD-042 chiusi con l'evidenza.
```

---

## Blocco 7 — Storage e condivisione (TD-038, S-4)

**Perché.** Parser e renderer ZFS/Samba/Docker sono stati validati solo su fixture. TD-038 (priorità 35, la più alta
aperta) dice che nessun `zpool`, `exportfs` o `docker compose` ha mai girato. S-4 chiede golden test da almeno 10
output reali di `zpool status` su due versioni di OpenZFS. La condivisione ha bisogno di un client Windows reale e
della persistenza al reboot.

**Quando.** Dopo il Blocco 2, con pool file-backed del Blocco 0 e un client Windows sulla stessa rete.

**Dove.** `internal/storage`, `internal/shares`, `internal/privd/storage.go`, `internal/privd/shares.go`,
`test/fixtures/`, `docs/modules/storage.md` §7–§9, TD-038.

**Prompt.**

```text
Valida storage e condivisione su ZFS e Samba reali e registra le fixture mancanti.

1. Pool: crea un pool da due immagini file-backed, poi `zpool status`, `zfs list`, scrub, export e import.
   Confronta l'output reale con quello dei parser e correggi ogni differenza (campi nuovi, ordine, spazi, stato
   sconosciuto). Un campo sconosciuto non deve far crashare il parser: aggiungi il caso alla fixture.
2. Raccolta S-4: cattura almeno 10 output di `zpool status` da OpenZFS 2.2 e 2.3 nei casi healthy, degraded,
   resilvering, scrubbing, errors, spares, cache/log, disco rimosso. Salvale in test/fixtures/zpool/ con un nome
   descrittivo e sanitizza seriali, WWN e hostname. Aggiungi i golden test.
3. Dataset e snapshot: crea un dataset con quota, snapshot, modifica un file, rollback, ripristino di un singolo file.
   Verifica i casi di rifiuto: nome non valido, `..`, `.zfs`, directory, symlink in un componente del path.
4. Distruttivi: destroy con nome digitato e step-up; senza step-up 403; con nome sbagliato rifiuto. Verifica che il
   pool non venga distrutto se il nome non coincide.
5. Samba: crea una share, applicala, montala da un client Windows e da un client Linux, leggi e scrivi secondo ACL.
   Cambia `smb.conf` a mano, verifica il chip di drift e riapplica. Riavvia la VM e verifica che la share e gli
   export persistano. `testparm -s` deve restare pulito.
6. NFS: esporta, monta, verifica `exportfs -ra` e la persistenza al reboot.
7. Decidi e documenta `zpool replace` e `zpool import`: non sono un gate 1.0 (sono nelle limitazioni note). Se li
   implementi, aggiungi metodi al helper con argv ricostruito, route, UI e test; altrimenti lascia la limitazione
   scritta e apri un TD con priorità.
8. Aggiorna docs/modules/storage.md §7–§9, TD-038, RELEASE §3 P5/P6, e committa le fixture sanitizzate.

Criterio di accettazione: i parser gestiscono gli output reali delle due versioni, i test distruttivi si comportano
come documentato, Windows e Linux leggono e scrivono, la persistenza al reboot è verificata. TD-038 chiuso.
```

---

## Blocco 8 — Add-on e Repo-Papers (TD-006, TD-008, crash loop)

**Perché.** P7 ha due buchi: il proxy per sottodominio isolato (TD-006) e la firma del catalogo, e la regola
`addon.restart` non vede un crash loop perché `Crashed` non ha un produttore. P8 ha bisogno di rete reale e di
telemetria per fonte (TD-008). Il permission review del manifest è un criterio di P7.

**Quando.** Dopo i blocchi 0 e 2; il crash loop dopo il Blocco 9 se vuoi la catena di alert completa.

**Dove.** `internal/addons`, `internal/health` (`collect.go`, `health.go`), `internal/privd/compose_lifecycle.go`,
`internal/repopapers`, `docs/modules/addons.md` §6–§7, `docs/modules/health.md` §2 e §6, `docs/modules/repo-papers.md`.

**Prompt.**

```text
Chiudi i buchi di add-on e Repo-Papers.

Add-on:
1. Ciclo completo dal catalogo: install, start, stop, update, rollback, remove (con e senza deleteData). Verifica
   che ogni azione sia un job o risponda in modo coerente, che il manifest sia validato e che un campo sconosciuto
   venga rifiutato.
2. Permission review: il manifest dichiara permessi/volumi; la UI deve mostrarli prima dell'installazione e la
   conferma deve essere registrata nell'audit. Se manca, implementala.
3. Crash loop: nel collector health, leggi `docker compose ps` tramite il metodo helper già esistente
   (`compose.list`) e popola `Crashed` quando un container è in restart loop o è uscito con exit code diverso da 0
   ripetutamente. Aggiungi la regola/il segnale a `internal/health` con test sul caso "3 riavvii in un'ora" e
   "container fermo per scelta". Aggiorna docs/modules/health.md §2 e §6 (rimuovi "not implemented").
4. Firma del catalogo: decidi tra implementare la verifica della firma del manifest (chiave pubblica inclusa nel
   pacchetto, verifica prima dell'installazione) o accettarla come limitazione 1.0. Se implementi, aggiungi test per
   firma valida, firma alterata, chiave sconosciuta e manifest senza firma. Se accetti, apri un TD con priorità e
   scrivilo nelle note di rilascio.
5. TD-006 (proxy sottodominio): non è un gate 1.0. Verifica che il fallback a link diretto funzioni e che la
   limitazione sia scritta. Non implementare DNS-01 in questo blocco.

Repo-Papers:
6. Con rete reale: forza un refresh, verifica parsing GitHub/arXiv/HF, ordinamento deterministico, cold start,
   topic filter, saved/hidden/read, spegnimento di una fonte (deve essere saltata e la cache restare).
7. Telemetria per fonte: ultimo fetch, ultimo errore, rate limit residuo se l'API lo espone. Mostrala nel pannello
   Sources e non loggare token. Aggiungi un test con risposte 403/429 e `Retry-After`.
8. Aggiorna docs/modules/addons.md §7, docs/modules/repo-papers.md §7–§8, TD-006, TD-008, RELEASE §3 P7/P8.

Criterio di accettazione: il ciclo add-on funziona su Docker reale, il crash loop produce un alert, il permission
review è visibile e auditato, le fonti Repo-Papers gestiscono errori e rate limit. Ogni voce non chiusa è un TD con
priorità e una riga nelle limitazioni note.
```

---

## Blocco 9 — SMTP reale (TD-041)

**Perché.** Il canale mail è stato provato solo contro un server finto. Mancano un relay reale, STARTTLS con un
certificato vero, la gestione dei bounce e dei `550`. Un alert che non arriva è peggio di nessun alert.

**Quando.** Dopo il Blocco 1, con un relay raggiungibile (Postfix locale o un provider con credenziali di test).

**Dove.** `internal/health` (`notify.go`, `smtp.go`), `internal/api` (settings SMTP), `docs/modules/health.md` §4,
TD-041, `docs/RELEASE.md` §5.

**Prompt.**

```text
Valida il canale SMTP contro un relay reale e chiudi TD-041.

1. Configura Postfix locale con STARTTLS e un certificato self-signed, oppure usa un relay di test con credenziali.
   Configura il canale da Settings → System: host, porta 587, starttls, sender, due destinatari, credenziali.
2. Genera un alert reale (per esempio abbassa temporaneamente la soglia di un disco o usa `POST /alerts/check` con
   uno stato non sano) e verifica l'arrivo della mail, l'oggetto RFC 2047, il corpo UTF-8 e il contenuto.
3. Prova i trasporti: starttls (server che non offre STARTTLS = errore chiaro), tls implicito su 465, none su
   localhost. Verifica i timeout e i due retry (1 s, 4 s).
4. Prova un rifiuto 550 e un bounce: il messaggio deve essere loggato senza password, l'alert deve restare in inbox
   e non essere marcato come notificato.
5. Verifica che la password non compaia mai in GET /settings/smtp, nell'audit, nei log di yubeosd o nel journal.
   Salva di nuovo con password vuota: deve conservare quella esistente.
6. Annota le aspettative SPF/DKIM per un relay reale (una riga nel doc) e cosa serve se il relay è esterno.
7. Aggiorna docs/modules/health.md §4, TD-041 e RELEASE §5.

Criterio di accettazione: una mail reale arriva, i tre trasporti si comportano come documentato, un 550 non perde
l'alert, nessun segreto trapela. TD-041 chiuso con l'output.
```

---

## Blocco 10 — Qualità, copertura e CI

**Perché.** [TESTING](../TESTING.md) §5 chiede ≥ 80 % su `internal/{auth,privd,files,storage,addons,repopapers}` e
≥ 70 % complessivo. Oggi `internal/auth` è al 43,6 % (il più basso), `health` al 67,9 %, `addons` al 70,8 %.
TD-020 (driver SQLite puro-Go mai provato in CI), TD-043 (Playwright mai eseguito) e TD-011 (nessun test visuale)
sono debiti di test, non feature.

**Quando.** In parallelo ai blocchi 3–9; il job Playwright dopo il Blocco 4.

**Dove.** `internal/*_test.go`, `.github/workflows/ci.yml`, `web/e2e/`, `web/package.json`, `docs/TESTING.md`,
`go.mod`.

**Prompt.**

```text
Alza la qualità dei test e chiudi i debiti di test.

1. Misura: `go test -coverprofile=cover.out ./internal/...` e `go tool cover -func=cover.out | sort -k3 -n | head -40`.
   Riporta la tabella per package.
2. `internal/auth` è al 43,6 %: scrivi test per i rami non coperti (setup link scaduto/usato, lockout, token scopes,
   step-up, trusted device, errori dell'helper). Target ≥ 80 %. Non testare i getter: testa i rami di errore e le
   decisioni di sicurezza.
3. Porta gli altri package sotto target (`health` 67,9 %, `addons` 70,8 %, `audit` 77,6 %) almeno alla soglia, e il
   totale ≥ 70 %. Aggiungi il numero al report, non un badge.
4. TD-020: assicurati che la CI usi il driver pure-Go `modernc.org/sqlite` (quello spedito) e non il driver C.
   `make deps` + `go test ./...` in CI; correggi ogni differenza di dialetto. Aggiorna il TD.
5. TD-043: aggiungi un job CI che installi Chromium con `npx playwright install --with-deps chromium` e lanci
   `npm run test:e2e` contro `yubeosd --demo`. Se il job non può girare su GitHub-hosted, usa un runner self-hosted
   o il VM lab e scrivilo. Il test deve fallire quando un selettore si rompe, non essere saltato in silenzio.
6. TD-011: decidi se introdurre Storybook + visual regression prima o dopo la 1.0. Se dopo, lascia il TD con una data;
   se prima, aggiungi almeno le pagine dashboard, files, disks, sharing con due temi.
7. Contract test: il middleware di validazione delle risposte è pianificato in TESTING §1. Valuta se aggiungerlo ora
   (una risposta fuori schema deve fallire in CI). Se non ora, scrivilo come TD con priorità.
8. Aggiorna docs/TESTING.md con i numeri reali e i job presenti, e CHANGELOG se cambia il processo.

Criterio di accettazione: copertura sopra le soglie con numeri citati, CI verde sul driver puro-Go, Playwright
eseguito almeno una volta con output, TD-020 e TD-043 chiusi o motivati.
```

---

## Blocco 11 — Revisione di sicurezza indipendente e rischi residui

**Perché.** [RELEASE](../RELEASE.md) §5 chiede una revisione indipendente del flusso di autenticazione e del codice
privilegiato. Quella registrata in [CODE-REVIEW](CODE-REVIEW.md) §8 è un'autorevisione. Restano aperti F-4 (il helper
non verifica un ticket di step-up), TD-001 (CSP con `unsafe-inline`) e TD-023. "Zero finding critici/alti" è un gate
del tag.

**Quando.** Dopo i blocchi 3 e 6, prima del 12. La revisione esterna va prenotata con anticipo.

**Dove.** `cmd/yubeos-priv`, `cmd/yubeos-userd`, `cmd/yubeos-fsworker`, `internal/privd`, `internal/priv`,
`internal/auth`, `internal/api`, `internal/files`, `internal/addons`, `packaging/`, `docs/SECURITY.md`,
`docs/engineering/CODE-REVIEW.md`.

**Prompt.**

```text
Prepara e gestisci la revisione di sicurezza indipendente della 1.0.

1. Congela lo scope: `cmd/yubeos-priv`, `cmd/yubeos-userd`, `cmd/yubeos-fsworker`, `internal/privd`, `internal/priv`,
   `internal/auth`, `internal/api`, `internal/files`, `internal/addons`, `packaging/`. Fornisci al revisore:
   docs/SECURITY.md, docs/AUTHENTICATION.md, docs/REMOTE-ACCESS.md, CODE-REVIEW §1–§5, l'elenco dei metodi del helper
   e il threat model (A1–A7).
2. Raccogli i finding in una tabella con severità e stato, come CODE-REVIEW §8. Un finding critico o alto va corretto
   prima del tag; uno accettato va scritto in SECURITY §11 con la mitigazione.
3. F-4: progetta e implementa il ticket di step-up end-to-end. Il daemon riceve un ticket firmato (HMAC con chiave
   del helper, scadenza ≤ 5 min, legato a metodo e risorsa) e il helper lo verifica prima dei metodi distruttivi.
   Aggiungi test per ticket assente, scaduto, riusato, con metodo o risorsa diversi. Se non è fattibile prima del
   tag, ri-scora il finding e scrivilo nelle note.
4. TD-001: rimuovi `style-src 'unsafe-inline'`. Sposta i token del tema su `adoptedStyleSheets` o su un nonce
   per-richiesta, aggiorna la CSP in `internal/api` e i test degli header. Verifica che i temi funzionino ancora.
5. TD-023: verifica che il fail-closed per le origini remote sia implementato (Blocco 3) e che il fail-open resti
   solo su localhost; aggiungi il test che lo dimostra.
6. Ripeti l'hostile-input suite: `go test ./internal/privd/... -tags hostile`.
7. Aggiorna docs/SECURITY.md §11, CODE-REVIEW (nuova sezione con data e revisore), RELEASE §5.

Criterio di accettazione: tabella dei finding completa, zero critici/alti aperti, F-4 chiuso o accettato con motivo,
CSP senza `unsafe-inline`, suite hostile verde. La revisione è fatta da una persona che non ha scritto il codice.
```

---

## Blocco 12 — Repository apt, firma, install.sh e tag v1.0.0

**Perché.** [RELEASE](../RELEASE.md) §6 e Item 13: oggi il `.deb` è non firmato e non esiste un repository, quindi
non esistono aggiornamenti di sicurezza. `install.sh` non è mai stato provato contro un `.deb` pubblicato. Il tag
`v1.0.0` è l'ultimo passo e deve partire solo da un albero verde.

**Quando.** Dopo tutti i blocchi precedenti. Serve una chiave GPG di rilascio e il secret `APT_GPG_PRIVATE_KEY` nel
repository GitHub.

**Dove.** `packaging/apt/publish.sh`, `packaging/apt/yubeos.list`, `packaging/apt/README.md`,
`.github/workflows/release.yml`, `scripts/install.sh`, `scripts/build-deb.sh`, `docs/DEPLOYMENT.md`,
`docs/RELEASE.md`.

**Prompt.**

```text
Pubblica un repository apt firmato e prepara il rilascio 1.0.

1. Genera o recupera una chiave GPG di rilascio (RSA 4096 o ed25519), esporta la privata nel secret GitHub
   `APT_GPG_PRIVATE_KEY` e metti la pubblica nel keyring del repository; l'impronta va in packaging/apt/yubeos.list.
   Non committare mai la privata.
2. Esegui `packaging/apt/publish.sh` sui .deb di release e verifica: `apt update` sul client, `apt install yubeos`,
   `apt policy yubeos`, `apt install --only-upgrade yubeos`, rollback con `apt install yubeos=<versione>`.
   La firma deve essere verificata senza `--allow-unauthenticated`.
3. Firma anche il .deb o aggiungi un'attestazione (cosign/Sigstore) e documenta la scelta. Aggiorna SHA256SUMS e
   il workflow di release perché pubblichi anche il repository o i suoi metadati.
4. Prova `scripts/install.sh` contro il .deb pubblicato: `curl -fsSL .../install.sh | sudo bash` e
   `sudo ./install.sh v1.0.0`. Poi i casi negativi: SHA256SUMS alterato (deve fallire), architettura sbagliata
   (errore chiaro), tag inesistente.
5. Aggiorna docs/DEPLOYMENT.md con i comandi del repository e la chiave, e docs/RELEASE.md §6.
6. Solo quando tutti i blocchi 0–11 sono chiusi o accettati: aggiorna CHANGELOG.md con la sezione 1.0 (breaking
   changes, migrazioni, limitazioni note), rigenera gli screenshot dal build di release e registra il video demo.
   Salva le immagini in docs/images/ e aggiorna il tutorial.
7. Crea il tag `git tag -a v1.0.0 -m "Yubeos 1.0.0"` e pushalo. Il workflow release.yml deve produrre .deb,
   SBOM, SHA256SUMS e install.sh. Verifica gli asset della release e installa da lì su una VM pulita.
8. Aggiorna RELEASE §6: ogni casella spuntata con data e output, o elencata come limitazione nota.

Criterio di accettazione: `apt install yubeos` funziona da repository firmato su Ubuntu 24.04 e Debian 13, upgrade e
rollback funzionano, install.sh è verificato contro l'artefatto pubblicato, il tag v1.0.0 esiste con i quattro asset.
```

---

## Blocco 13 — Coerenza documentale e burn-down del debito

**Perché.** Alcune frasi della documentazione contraddicono il codice e si contraddicono tra loro. Chi legge perde
tempo e il revisore non sa quale stato credere. Le contraddizioni trovate nell'audit:

- `docs/TESTING.md` §1 (riga "Integration (real)") dice che il binario fsworker esiste ma `/files/*` non lo usa:
  falso dal 2026-12-09 (stage 3 cablato).
- `docs/ROADMAP.md` P4, paragrafo "Stage 2 (kernel isolation)": "`internal/files` still runs the operations in
  `yubeosd`, so the kernel does not decide yet" — contraddice lo stage 3 nello stesso documento.
- `docs/SECURITY.md` §3 dice che gli scope dei token "are not yet enforced on every mutating route" e cita TD-021,
  mentre TD-021 è chiuso dal 2026-12-04 con gli scope applicati.
- `docs/ROADMAP.md` P1 dice "there is no job registry" e "Not delivered: jobs tray", mentre `internal/jobs` esiste e
  l'activity tray è usata (ARCHITECTURE §…, TESTING §5.1).
- `docs/RELEASE.md` apre con "State on 2026-12-07" ma contiene voci del 2026-12-09.

**Quando.** Continuo; almeno una passata prima del Blocco 12.

**Dove.** I file citati sopra, più `CHANGELOG.md`, `README.md`, `README.it.md`, `docs/API.md`.

**Prompt.**

```text
Allinea la documentazione allo stato reale del codice e chiudi il burn-down del debito.

1. Correggi le contraddizioni note: TESTING §1 (fsworker), ROADMAP P4 stage 2 (switch fatto), SECURITY §3 (TD-021
   chiuso, scope applicati), ROADMAP P1 (job registry e activity tray esistono), RELEASE (data di stato).
   Per ognuna, cita nel commit la frase vecchia e quella nuova.
2. Cerca altre frasi "not implemented", "planned", "still", "does not yet" nei doc e verifica ognuna contro il codice.
   Correggi o apri un TD. Non lasciare una frase ambigua: o è vera, o ha un TD.
3. Verifica i link e gli anchor: `make docs` (lychee) e `scripts/validate-schemas.py`.
4. Ri-scora ogni TD aperto con la formula (Impact + Risk) × (6 − Effort). Chiudi quelli risolti dai blocchi 0–12;
   per i rimanenti scrivi "Revisit when" con una data o un evento. Mantieni ≤ 10 item con priorità ≥ 40.
5. Aggiorna ROADMAP: stato di ogni fase, item aperti, backlog post-1.0. Aggiorna CHANGELOG con le voci della 1.0 e le
   limitazioni note (terminale, ACME, add-on signing, ZIP, replace/import, PAM, /ws/events).
6. Controlla README.md e README.it.md: stessi fatti, stessi comandi, stesse versioni minime.

Criterio di accettazione: nessuna contraddizione nota, link check verde, registro del debito coerente, CHANGELOG e
note di rilascio complete. Il commit è separato dai fix di codice.
```

---

## Blocco 14 — Dopo la 1.0 (facoltativo)

**Perché.** Alcune lacune non sono gate 1.0 ma restano nel prodotto. Vanno pianificate, non dimenticate.

**Quando.** Dopo il tag. Ognuna è un progetto a sé.

**Dove e cosa.**

| Lacuna | Dove | Prima decisione |
|---|---|---|
| `zpool replace` e `zpool import` dalla UI | `internal/storage`, `internal/privd/storage.go`, `/disks` | riusare il modello plan → conferma di pool create |
| ACME integrato (TD-013) | `internal/tls`, config `tls.mode=acme`, spike S-5 con Pebble | DNS-01 o HTTP-01 prima? |
| Proxy add-on su sottodominio (TD-006) | nuovo reverse proxy, wildcard DNS-01, ADR-0018 | isolamento origine vs complessità |
| Firma del catalogo add-on | `internal/addons`, manifest, chiave pubblica | firmare il manifest o l'immagine (digest)? |
| `auth.mode: pam` (TD-037) | `internal/auth`, `internal/privd` | PAM o OIDC/SSO? |
| `/ws/events` e jobs tray | `internal/jobs`, `internal/api`, web shell | eventi o polling con backoff? |
| GPU AMD/Intel, arm64, ISO appliance | collector, build, packaging | domanda reale degli utenti |
| Replica ZFS (`zfs send/recv`) | storage, helper | fuori scope finché non c'è un secondo host |

**Prompt.**

```text
Scegli UNA lacuna della tabella post-1.0 e trasformala in un piano eseguibile.

1. Scrivi un ADR o un item di ROADMAP con: problema, alternativa scelta, alternative scartate, impatto su sicurezza
   e compatibilità, criteri di accettazione misurabili.
2. Definisci il contract prima del codice: OpenAPI, schema, migrazione, config.
3. Implementa a fette verticali: migration → repo → helper (se serve root) → API → UI → test → doc.
4. Verifica su VM reale e aggiorna RELEASE/ROADMAP/TECH-DEBT.

Criterio: nessuna feature senza un criterio di accettazione che un'altra persona possa eseguire.
```

---

## Ordine consigliato e dipendenze

```text
0 ─▶ 1 ─▶ 2 ─┬▶ 3 ─┐
             ├▶ 5  ├▶ 11 ─▶ 12
             ├▶ 6  │
             ├▶ 7  │
             └▶ 8 ─┘
1 ─▶ 4 ─▶ 10 (in parallelo a 3–9)
1 ─▶ 9
13 in parallelo, ultima passata prima di 12
```

Regola pratica: non aprire il Blocco 12 finché una casella di RELEASE §1–§6 è aperta senza una riga di motivazione.
Una limitazione scritta è accettabile; una casella vuota no.
