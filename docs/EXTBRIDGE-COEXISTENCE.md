# Kimi Browser Extension Coexistence Contract (`KimiWork +` & `KimiCode+`)

When both **KimiWork +** and **KimiCode+** are installed on the same machine, both can optionally bridge the official Kimi browser extension (`agent-gw.kimi.com`). Because the OS automatic proxy (`PAC`) slot and quick-action replacement target are globally singular, both products follow this lightweight **Scheme A (Single-Owner Lease + Peaceful Handover)** contract so they never fight over, misclassify, or delete each other's proxy configuration.

## 1. Static Namespace Isolation

| Field | `KimiWork +` | `KimiCode+` |
|---|---|---|
| `appId` | `kimiwork-plus` | `kimicode-plus` |
| `appName` | `KimiWork +` | `KimiCode+` |
| Default loopback port | `28766` | `28767` |
| Canonical PAC path | `/kwp-extbridge.pac` (also serves legacy `/extbridge.pac`) | `/kcp-extbridge.pac` |
| Scoped local CA CommonName | `KimiWork+ Local Extension CA` | `KimiCode+ Local Extension CA` |
| Injected model ID prefix | `kwp/` | `kcp/` |
| Health probe endpoint | `GET http://127.0.0.1:<port>/health` | `GET http://127.0.0.1:<port>/health` |

Health response JSON fields:
```json
{
  "ok": true,
  "appId": "kimiwork-plus",
  "appName": "KimiWork +",
  "targetHost": "agent-gw.kimi.com",
  "listenAddr": "127.0.0.1:28766",
  "port": 28766,
  "pacPath": "/kwp-extbridge.pac",
  "modelPrefix": "kwp/"
}
```

## 2. Shared Lease File

- **macOS / Linux**: `~/.kimi-plus/extbridge-lease.json`
- **Windows**: `%LOCALAPPDATA%\KimiPlus\extbridge-lease.json` (fallback `%USERPROFILE%\.kimi-plus\extbridge-lease.json`)

```json
{
  "schemaVersion": 1,
  "owner": {
    "appId": "kimiwork-plus",
    "appName": "KimiWork +",
    "port": 28766,
    "pacUrl": "http://127.0.0.1:28766/kwp-extbridge.pac",
    "modelPrefix": "kwp/",
    "pid": 12345,
    "updatedAt": 1797500000000
  },
  "originalProxy": {
    "capturedBy": "kimiwork-plus",
    "capturedAt": 1797500000000,
    "darwinServices": [],
    "winHadUrl": false,
    "winPreviousUrl": ""
  },
  "peers": []
}
```

> `peers` is reserved for future optional federated model merging (Scheme B) without breaking `schemaVersion: 1`.

## 3. Coexistence Rules (Mandatory for Both Apps)

1. **Classify OS PAC into 4 buckets**: `none`, `self`, `sibling` (known Kimi Plus family path or matching `lease.owner`), and `third_party`.
2. **Never overwrite `third_party`**: treat genuine third-party PAC scripts as a conflict and leave them untouched.
3. **Never steal from a sibling in background sync**: startup and silent background sync must peacefully yield when OS PAC belongs to a sibling app.
4. **Peaceful handover on explicit user action**: when the user clicks "改由本软件接管", update OS PAC to this app's canonical PAC URL and update `lease.owner`, **strictly preserving `lease.originalProxy`** (never recording a sibling's PAC URL as the original user proxy).
5. **Never restore or delete a sibling's PAC**: on disable, exit, or CA uninstall, if live OS PAC currently belongs to a sibling app, leave OS PAC and `lease` completely untouched.
6. **Clean original restoration**: only when live OS PAC belongs to `self` does restore revert OS PAC from `lease.originalProxy` and clear `lease.owner` + `lease.originalProxy`.
