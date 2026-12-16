# Yubeos

Il sistema operativo del tuo NAS, in una pagina web. Yubeos gestisce dischi ZFS, cartelle condivise, terminale,
macchine virtuali, add-on e molto altro da un'interfaccia unica, con un servizio privilegiato separato che esegue solo
le operazioni autorizzate.

> La documentazione di progetto è in inglese (`docs/`). Questa pagina è una panoramica in italiano.

## Cosa fa

- **Dashboard** — CPU, RAM, rete, dischi, avvisi di salute, con storico.
- **Esplora file** — più cartelle radice, permessi per account e gruppo, upload atomico, ZIP, anteprima e editor di
  testi, estrazione di archivi.
- **Dischi e pool** — inventario dischi, SMART, creazione e scrub dei pool ZFS, dataset, snapshot, policy di
  conservazione, ripristino di un singolo file.
- **Condivisione** — SMB e NFS generati da Yubeos, con controllo della deriva e password SMB per utente.
- **Terminale** — sessioni PTY nel browser, tab, riconnessione, registrazione delle sessioni.
- **Macchine virtuali** — elenco, creazione, avvio, spegnimento e console seriale dei domini libvirt.
- **Add-on** — catalogo CasaOS, import di un file compose, log dei container, aggiornamento e rollback.
- **Repo-Papers** — repository e paper ordinati per rilevanza, con sorgenti GitHub, arXiv e Hugging Face Daily
  Papers (ogni sorgente si accende o si spegne dal pannello Sources).
- **Sicurezza** — Argon2id, passkey WebAuthn, TOTP, dispositivi fidati, token API, audit con catena di hash,
  blocco degli indirizzi e modalità remota con HSTS.

## Requisiti

- Linux x86_64: Ubuntu 24.04 (primario) o Debian 13.
- Go 1.26 o successivo per compilare, Node 22 o successivo per la parte web (è la versione della CI).
- Per i pool reali: OpenZFS 2.2 o successivo. Per le VM: libvirt/QEMU. Per gli add-on: Docker con Compose.

## Installazione rapida

```sh
make build        # binari in ./dist
make test         # test Go e web
make demo         # interfaccia su https://localhost:8443 con dati finti
```

Per un'installazione reale, crea il pacchetto Debian e installalo:

```sh
make deb
sudo apt install ./dist/yubeos_*_amd64.deb
sudo yubeosctl doctor
```

Il pacchetto installa due servizi: `yubeosd` (interfaccia e rete, senza privilegi) e `yubeos-priv` (helper locale che
esegue solo i metodi registrati). Il primo account si crea con `sudo yubeosctl user add <nome>`.

## Configurazione

Il file predefinito è `/etc/yubeos/config.yaml`. Ogni valore si può impostare anche con una variabile `YUBEOS_*`.
Esempi utili:

```yaml
server:
  listen: ":8443"
  exposure: lan            # lan | remote

files:
  roots:
    - path: /srv/media
      label: Media
      groups: [media]
      mode: rw             # rw | ro

terminal:
  allowUsers: false        # il terminale resta solo agli amministratori
  recordSessions: true
```

`sudo yubeosctl dropin --reload` rigenera le eccezioni di sistema dopo una modifica delle cartelle radice.

## Documentazione

- [Architettura](docs/ARCHITECTURE.md)
- [Installazione](docs/DEPLOYMENT.md)
- [Sicurezza](docs/SECURITY.md)
- [Roadmap](docs/ROADMAP.md)
- [Debito tecnico](docs/engineering/TECH-DEBT.md)
- [Manuale e tutorial](docs/tutorial/README.md) — da `make demo` all'installazione reale, giro delle sezioni e
  riferimento dei comandi
- [API](docs/API.md) · [Modello dei dati](docs/DATA-MODEL.md) · [Prova e test](docs/TESTING.md)

## Licenza

Apache-2.0. Vedi [LICENSE](LICENSE).
