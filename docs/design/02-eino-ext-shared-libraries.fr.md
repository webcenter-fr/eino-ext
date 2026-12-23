# eino-ext bibliothèques partagées — Conception technique

> **Portée :** les bibliothèques partagées d'eino-ext dans ce dépôt — la
> machinerie de sûreté / approbation / mutation, la mémoire conversationnelle
> (historique), la compaction de contexte, les économies de coûts &
> l'observabilité, l'agent de mémoire long terme, les callbacks, les helpers
> `libs/`.
>
> **Documents associés :**
> - [`01-eino-framework-and-adk.fr.md`](./01-eino-framework-and-adk.fr.md) — le
>   framework eino et son sous-package `adk` (lecture préalable).
> - Plan d'implémentation : [`.opencode/plans/mcp-servers-per-tool-family.md`](../../.opencode/plans/mcp-servers-per-tool-family.md)
> - English : [`02-eino-ext-shared-libraries.en.md`](./02-eino-ext-shared-libraries.en.md)

---

## 1. Introduction

**eino-ext** étend eino avec des briques de production. Son organisation :

```
components/   abstractions de composants eino + extensions spécifiques au projet
  tool/       familles d'outils (kubernetes, argocd, prometheus, grafana, sparkhistory, …)
  model/      composants modèle (copilot, chatmodel, …)
  middleware/ middlewares adk (safety, contextopt, promptenhance, agentattr)  ← extension projet
  memory/     historique conversationnel (memory, session, runner, file, opensearch)
  agent/      agents adk (memory, profilesupervisor)
  document/ indexer/ retriever/ prompt/   (composants eino)
callbacks/    implémentations de callbacks.Handler (activity, log, oteltrace)
libs/         bibliothèques partagées non liées à un composant
  toolkit/    helpers transverses (safety, confirm, validate, filter, …)
  contentcomp costtrack counter docid modelsdev otelmetrics sparkhistory
  promptenhance  summarizer
```

**Principes de conception** (depuis `CONTRIBUTING.md` / `AGENTS.md`) :

- Chaque `Config` porte des tags `validate` + `jsonschema` ; chaque `New...`
  appelle `libs/toolkit/validate.Struct` **après** avoir appliqué les défauts.
- Chaque constructeur prend `ctx context.Context` en premier paramètre et le
  propage.
- Les erreurs sont enveloppées avec `emperror.dev/errors`.
- Chaque package fournit un `*_test.go` table-driven et un `README.md` ; chaque
  composant fournit un probe `check.go` retournant `checkup.Results`.
- Pas d'en-tête de licence. Nommage : `ToJSON`, `URL`, `OpenSearch`, `GitHub`, `ID`.
- La logique partagée vit dans `libs/toolkit/` ; la duplication entre packages
  d'outils y est extraite.

---

## 2. Vue d'architecture

```mermaid
flowchart TB
    subgraph app["Application (eino + adk)"]
        AGENT["adk.ChatModelAgent<br/>+ adk.Runner"]
        MODEL["model.ToolCallingChatModel"]
        TOOLS["components/tool/*<br/>(kubernetes, argocd, …)"]
        AGENT --> MODEL
        AGENT --> TOOLS
    end

    subgraph middlewares["middlewares adk (Handlers)"]
        SAFETY["middleware/safety<br/>audit · politique CEL · porte · autorisation"]
        CTXOPT["middleware/contextopt<br/>compaction de contexte"]
        PE["middleware/promptenhance<br/>réécriture de prompt + confirmation humaine"]
        ATTR["middleware/agentattr<br/>attribution d'agent"]
    end
    AGENT --- middlewares

    subgraph obs["observabilité (callbacks.Handler)"]
        ACT["callbacks/activity<br/>bus d'événements + SSE + métriques"]
        LOG["callbacks/log"]
        OTEL["callbacks/oteltrace"]
        COST["libs/costtrack<br/>tarification + Prometheus + snapshots"]
    end
    app --- obs
    ATTR -. "définit le ctx agent" .-> ACT

    subgraph mem["mémoire (historique)"]
        SESS["memory/session<br/>SessionManager · Turn"]
        RUN["memory/runner<br/>pont adk ↔ session"]
        STORE["memory/file · memory/opensearch<br/>(backends memory.Memory)"]
        SESS --> STORE
        RUN --> SESS
    end
    app --- mem

    subgraph ltm["agent mémoire long terme"]
        MAGENT["agent/memory<br/>(retrieve → enrich → extract → store)"]
        MSTORE["agent/memory/file · opensearch<br/>(backends MemoryStore)"]
        MAGENT --> MSTORE
    end
    app --- ltm

    subgraph libs["libs/"]
        TK["toolkit (safety, confirm, validate, filter, …)"]
        CC["contentcomp (+jsoncrush, shellout)"]
        MD["modelsdev (catalogue + pricer)"]
        CNT["counter"]
    end
    middlewares --- libs
    obs --- libs
    ltm --- libs

    subgraph space["espace de travail de session (libs/toolkit/workspace)"]
        WSTORE["Store<br/>I/O texte atomique · quotas · os.Root"]
        WFILE["outils file_*<br/>read/write/list/glob/search"]
        WSH["shell_exec<br/>/workspace = session courante"]
        WOFF["middleware d'offload<br/>reduction amont"]
        WCTX["Backend contextopt<br/>content/sha256/..."]
        WSTORE --> WFILE
        WSTORE --> WSH
        WSTORE --> WOFF
        WSTORE --> WCTX
    end
    TOOLS --- space
    middlewares --- space
```

Un `workspace.Store` propre à la session est l'unique surface fichiers partagée
par les outils `file_*`, les sandboxes du shell (sidecar Kubernetes par défaut,
Dagger en opt-in explicite), le middleware d'offload et `contextopt`. Le modèle ne conserve qu'un chemin relatif (par exemple
`outputs/trunc/kubernetes_pod_log/ab12cd34.txt`) puis lit une plage de lignes ou
un résultat de recherche à la demande : c'est le motif « contexte juste-à-temps »,
et non un remplacement de la mémoire conversationnelle ou sémantique.

---

## 3. Familles d'outils — `components/tool/*`

Chaque famille d'outils suit le même contrat :

| Élément | Rôle |
|---|---|
| `Configs` | `map[string]Config` — instances nommées (clusters pour kubernetes, instances pour argocd/prometheus/grafana) |
| `NewAllTools(ctx, configs, …)` | construit tous les outils (lecture + écriture) en `[]tool.InvokableTool` |
| `NewReadOnlyTools(ctx, configs, …)` | construit uniquement les outils en lecture |
| `WriteToolNames()` | liste statique des noms d'outils d'écriture (pilote la porte de sûreté) |
| `NewAllToolsWithSafety(ctx, configs, …, safetyCfg)` | outils + middleware de sûreté pré-configuré |
| `Check(ctx, configs)` | probe de connectivité/RBAC → `checkup.Results` |
| `check.go` + `check_test.go` | le checkup, selon CONTRIBUTING |

L'**argument cible** diffère selon la famille et est réutilisé par les couches de
sûreté/authz : `cluster` pour kubernetes, `instance` pour argocd / prometheus /
grafana / github.

| Famille | Arg. instance | Outils lecture | Outils écriture |
|---|---|---|---|
| `kubernetes` | `cluster` | cluster_list, list, describe, pod_log | pod_exec, resource_create, resource_patch, resource_delete, resource_apply |
| `argocd` | `instance` | instance_list, application_list/describe, certificate_list, cluster_list/describe, project_list/describe, repository_list/describe | application_create, application_delete, application_sync |
| `prometheus` | `instance` | instance_list, metric, target_list | — (aucun) |
| `sparkhistory` | `instance` | instance_list, application_list/describe, job, stage_list/diagnose, task_list, executor_list, sql_list/describe, environment, streaming | — (aucun) |
| `grafana` | `instance` | instance_list, dashboard, datasource, query, dashboard_validate | dashboard_write |
| `github` | `instance` | instance_list, issue_list/get, pr_list/get, org_repo_list, repo_search, repo_clone, repo_pull, file_read, file_search, file_list, file_write, file_edit, file_delete, file_copy, file_move, branch_checkout, status, diff | branch_create, release_create, issue_create/comment, pr_create/comment/review/suggest_change/request_reviewers, repo_settings_update, webhook_upsert, commit_push |

Autres familles présentes dans le dépôt : `alertmanager`,
`shell` (sidecar Kubernetes par défaut, Dagger en opt-in explicite), `file`,
`s3`, `websearch`, `opensearch`, `opensearch_retriever`, `pipe`, `convertor`.

**Contrat pour les outils d'écriture** (documenté sur chaque `WriteToolNames()`) :
chaque nom listé **DOIT honorer `dryRun=true` comme un aperçu sans effet de
bord** — la porte de sûreté traite le dry-run comme toujours sûr, donc un outil
qui mutait pendant le dry-run permettrait à un appel non confirmé du modèle de
contourner la porte.

**Découverte et récupération « not found ».** Les descriptions des outils de
liste portent les règles de découverte : ne renseigner un identifiant de
portée (`namespace`, `project`) que s'il est confirmé, l'omettre pour chercher
dans toutes les portées, et suivre `paginateToken` / `page` jusqu'à la fin du
résultat ou jusqu'à satisfaction. Quand une ressource nommée est absente, les
chemins de lecture renvoient une erreur actionnable plutôt que le message brut
de l'API :

- un namespace manquant est signalé comme tel (avec les noms proches) avant
  d'incriminer le nom de la ressource — `describe`, `list`, `pod_log` et le
  dry-run de `pod_exec` l'utilisent ;
- les noms proches sont listés (inclusion, préfixe commun, distance de
  Damerau-Levenshtein bornée ; plafond 20) avec une consigne de reprise ;
- quand rien ne ressemble au nom demandé, l'erreur précise la portée cherchée et
  pointe vers l'outil de liste, pour que l'agent découvre lui-même l'identifiant.

`toolutil.CloseMatches` / `toolutil.NotFoundWithCandidatesError` portent ces
erreurs. Les outils d'écriture gardent la même règle : la recherche de candidats
ne s'exécute qu'en `dryRun=true`, jamais pendant une exécution réelle.

### 3.1 `sparkhistory` — famille Spark History Server en lecture seule

`components/tool/sparkhistory` expose 12 outils invokables sur un Spark History
Server (SHS) configuré par l'hôte. Tout le comportement HTTP appartient au
client autonome `libs/sparkhistory` : le composant porte la normalisation, les
bornes, la redaction et la présentation, pas un second transport.

```mermaid
sequenceDiagram
    autonumber
    participant A as Agent
    participant T as outils sparkhistory
    participant N as normalisation / bornes / redaction
    participant L as libs/sparkhistory.API
    participant R as Resty v2.17.2
    participant S as Spark History Server /api/v1

    A->>T: application_list(instance, filtres)
    T->>L: ListApplications(ApplicationQuery)
    L->>R: GET /applications?limit=scanLimit
    R->>S: chemin GET fixe + identifiants validés
    S-->>R: JSON borné
    R-->>L: corps bufferisé (plafond non compressé)
    L-->>T: []ApplicationInfo (DTO brut)
    T->>N: tri plus récent d'abord, filtre local, limites
    N-->>A: JSON compact + compteurs meta
```

Points de conception :

- **Deux couches, un seul transport.** `libs/sparkhistory` possède `Config`,
  `API`, la configuration Resty, la construction des chemins, `SparkTimestamp`,
  l'`APIError` typée et les DTO bruts SHS v1. Le composant eino embarque
  `sparkhistoryclient.Config`, construit un client par instance nommée triée et
  n'ajoute que `MaxPlanCharacters`, `MaxTextCharacters`, `MaxSQLNodes`.
- **Lecture seule par construction.** Chaque requête est un `GET` vers un chemin
  `/api/v1` fixe ; les identifiants doivent correspondre à
  `^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`, les IDs numériques sont non négatifs et
  `WriteToolNames()` est une slice vide allouée. Les redirections ne sont pas
  suivies ; aucun retry, debug ou log CURL n'existe.
- **Précédence d'authentification.** En-têtes fixes, puis
  `Accept: application/json` forcé, puis Basic si configuré, puis Bearer en
  dernier. Resty applique Basic avant le token, donc Bearer gagne ; les en-têtes
  `Authorization` fixes sont écrasés. Pas de Kerberos/SPNEGO : utiliser un
  reverse proxy authentifiant.
- **Bornes avant parsing.** `SetResponseBodyLimit(int)` plafonne le corps
  **non compressé** (16 MiB par défaut, 64 MiB max). `SetDoNotParseResponse`,
  `SetOutput`, `SetResult` et `SetError` sont volontairement inutilisés car ils
  contourneraient le plafond ou masqueraient les erreurs de transport. Le
  dépassement devient `ErrorKindResponseTooLarge` ; aucun corps partiel n'est
  décodé.
- **Taxonomie d'outils.** Découverte (`instance_list`, `application_list`,
  `application_describe`), preuves d'échec (`job`, `stage_list`,
  `stage_diagnose`, `task_list`), ressources/configuration (`executor_list`,
  `environment`), plans SQL (`sql_list`, `sql_describe`) et DStreams
  (`streaming`). Les tentatives d'application et d'étape sont des identifiants
  distincts ; `completed` sur une application n'est pas un succès.
- **Pagination.** Les applications n'ont pas d'API offset : `scanLimit` borne le
  scan et `scanLimitReached` est une heuristique. Les tâches et SQL exposent
  `nextOffset` seulement quand la page SHS brute est pleine, donc une dernière
  page vide est possible. Le filtrage SQL est local à la page ; la pagination
  suit les lignes brutes.
- **Diagnostic.** `stage_diagnose` émet au plus quatre appels séquentiels :
  l'étape avec summaries, un fallback `taskSummary` seulement si la distribution
  embarquée est absente (404 = en attente, `source: none`), puis des
  échantillons succès et échec triés `-runtime`. Les quantiles sont zippés par
  index avec un avertissement pour les tableaux courts ; les ratios valent
  `null` sur un dénominateur nul/absent ; les groupes d'échec sont limités à
  l'échantillon.
- **Redaction et erreurs.** Les corps d'erreur distants, la configuration
  normalisée, les textes d'erreur tâche/étape/streaming, les descriptions,
  plans et métriques SQL et les valeurs d'environnement passent par
  `libs/toolkit/redact` (`Text`, `Literals`, `Map`, `IsSensitiveKey`) avec des
  plafonds par champ. Les 401/403 utilisent des messages fixes sans corps.
  `IsHTTPStatus` / `IsResponseBodyTooLarge` évitent le matching de chaînes.
- **Comparaisons sans fan-out.** Il n'y a pas d'outil de comparaison. L'agent
  répète les appels déterministes de chaque côté, aligne la portée
  tentative/charge de travail, les quantiles fixes et les unités, et ne compare
  les vues AQE initiale/finale que si les marqueurs explicites
  `== Initial Plan ==` / `== Final Plan ==` existent.

### 3.2 `github` — le modèle de confiance assumé du clone local (SEC-004)

`components/tool/github` est délibérément scindé en deux moitiés :

| Moitié | Outils | Porte |
|---|---|---|
| API distante (le monde extérieur) | `issue_*`, `pr_*`, `release_create`, `branch_create`, `repo_settings_update`, `webhook_upsert`, `commit_push`, … | write tools gated (`WriteToolNames()`) |
| clone local de session (espace de travail jetable) | `repo_clone`, `repo_pull`, `file_write`, `file_edit`, `file_delete`, `file_copy`, `file_move`, `branch_checkout` | **volontairement non gated** |

**La décision de conception.** Le clone vit sous le workspace de session
(`libs/toolkit/workspace`), disparaît avec la session, et n'atteint un dépôt
distant **que** par `github_commit_push` — l'unique point de persistance gated.
Gater les huit mutations locales n'apporterait aucune sécurité : l'agent peut
produire les mêmes octets via `shell_exec` dans le même bac à sable, et le
contenu du dépôt est de toute façon contrôlé par le modèle ; la seule décision
digne de confiance est celle prise *au moment du push* (revue du diff +
autorisation hôte). Ce que les outils garantissent, c'est le **confinement** :
`fileutil.ValidateRelativePath` / `ResolveSymlinkSafe` gardent chaque écriture à
l'intérieur du clone de session, et les chemins `.git` sont refusés.

```mermaid
flowchart LR
    LLM["modèle"] --> CLONE["github_repo_clone / repo_pull<br/>(non gated, lecture réseau)"]
    LLM --> LOCAL["github_file_write / edit / delete / copy / move<br/>github_branch_checkout<br/>(non gated — clone de session uniquement)"]
    LOCAL --> WS[("clone de session<br/>workspace.Store")]
    CLONE --> WS
    WS --> PUSH{"github_commit_push<br/>GATED : Policy → dry-run → confirmed → ExecutionAuthorizer"}
    PUSH -- accord --> REMOTE[("dépôt distant GitHub")]
    PUSH -- refus --> REJ["rejet + audit(rejected)"]
```

`TestLocalMutationToolsAreIntentionallyUngated` fige le contrat : ces huit
outils restent dans l'ensemble lecture seule **et** hors de `WriteToolNames()`.
Modifier cette liste revient à modifier le modèle de confiance — les opérateurs
des serveurs MCP en dépendent.

### 3.3 `websearch` — `web_fetch` durci contre le SSRF (SEC-006)

`components/tool/websearch` résout lui-même la destination puis compose le
**IP validé**, si bien qu'un rebinding DNS entre le contrôle préalable et la
connexion ne peut pas rediriger la requête vers le réseau local :

- `checkSSRF` utilise `net.ParseIP` pour les IP littérales et la sémantique
  `egress.IsBlockedIP` ; les noms d'hôte passent par
  `egress.ResolveAndValidateHostFunc` avec le resolver du package
  (`Config.Resolver`) ou le resolver système — *toutes* les adresses renvoyées
  doivent être publiques, sinon l'appel échoue en fail-closed.
- Le `DialContext` du transport résout à nouveau et compose une adresse épinglée
  et validée (`ssrfSafeDialer`) : la connexion TCP ne peut pas atterrir sur une
  IP privée re-résolue.
- Les redirections sont réévaluées par `ssrfRedirectPolicy` (10 sauts max,
  schéma + hôte + IP revalidés à chaque saut).
- Les plages bloquées sont partagées avec le proxy d'egress : RFC1918,
  loopback, link-local (dont `169.254.169.254`), ULA/link-local IPv6, CGNAT,
  non spécifié et les autres blocs réservés (`egress.BlockedIPRanges`).
- **Politique de proxy.** Un `HTTP(S)_PROXY` d'environnement résoudrait la vraie
  destination et annulerait les deux contrôles ; donc, protection SSRF active,
  `getHTTPClient` refuse de construire un client si un proxy est configuré,
  **sauf** avec `Config.AllowProxy=true`. Ce drapeau ne se pose que si le proxy
  est lui-même un proxy appliquant l'egress (`libs/toolkit/egress`).
- `Config.HTTPClient` est l'échappatoire pour un transport fourni par
  l'appelant : il porte alors entièrement la protection SSRF.
  `Config.SkipSSRFCheck` est réservé aux tests.

### 3.4 `document/loader/github` — allowlist d'hôtes, identifiants par hôte (SEC-002)

`NewGithubLoaderWithConfig(ctx, &github.LoaderConfig{…})` enveloppe le loader
URL d'eino pour que le PAT GitHub ne puisse jamais être exfiltré vers un hôte
choisi par l'attaquant :

| Champ | Signification |
|---|---|
| `Token` | PAT pour les hôtes GitHub par défaut (`api.github.com`, `raw.githubusercontent.com`) |
| `GHESHost` / `GHESHostToken` | hôte GitHub Enterprise Server optionnel et son propre token |
| `AllowedHosts` | remplace l'allowlist par défaut (noms d'hôte seulement, validés par `validate.Struct`) |
| `Client` | client fourni par l'appelant ; si nil, un client durci est construit |

Refusés avant toute requête : les schémas non HTTPS, les hôtes hors allowlist,
le `userinfo` d'URL (`https://user@host/…`) et les ports autres que 443. Le
client durci a un timeout de 60 s, un budget de 10 redirections et un hook
`CheckRedirect` qui revalide chaque destination et **relie l'identifiant au
nouvel hôte** (il le retire quand l'hôte sort de l'allowlist). `tokenForHost`
garde strictement séparés le token GHES et celui de github.com.
`NewGithubLoader(ctx, token)` est le wrapper de commodité à deux arguments.

### 3.5 Redaction des identifiants dans les corps d'erreur — `grafana` / `copilot` (SEC-007)

Les corps d'erreur amont sont du texte influençable par un attaquant : un proxy
ou un endpoint malveillant peut renvoyer les identifiants qu'il a reçus.
`components/tool/grafana` (`(*grafanaClient).errorSecrets`) et
`components/model/copilot` (`errorSecrets`, `redactErrorBody`) passent donc
`redact.CredentialLiterals(username, password, bearerToken)` sur le corps
**avant** la troncature et avant qu'il n'atteigne un message d'erreur ou une
ligne de log. `CredentialLiterals(username, password, bearerToken)` renvoie les
valeurs brutes plus leurs formes dérivées (`Bearer <token>`,
`base64(user:password)` et `Basic <base64>`), et `redact.Literals` les efface en
commençant par les plus longues — un secret qui en contient un autre n'est pas
laissé à moitié — en les remplaçant par `redact.Placeholder` (`[REDACTED]`). La
troncature vient après, donc un corps partiellement redacté n'est jamais émis.


---

## 4. Machinerie de sûreté / approbation / mutation

Trois couches, toutes réutilisées par les serveurs MCP de `webcenter-fr/go-mcp-platform`. L'invariant
central : **l'exécution réelle d'un outil d'écriture requiert une autorisation de
l'application hôte portée dans `context.Context` — jamais l'argument
`confirmed=true` fourni par le modèle.**

### 4.1 `libs/toolkit/safety` — primitives partagées

| Fichier | Contenu |
|---|---|
| `types.go` | `OperationType` (create/update/delete/sync/exec), `Phase` (`read`/`dry-run`/`execute`/`rejected`), `MutabilityLevel` |
| `audit.go` | `AuditEvent{Timestamp, ToolName, CallID, Phase, Operation, Arguments, Result, Error, PolicyPass, Metadata, ApprovalID, ApproverSub, JTI, Decision, Policy, ArgsHash, ArgsTruncated}`, interface `AuditSink`, `AuditSinkFunc`, `LogSink` (logrus), `ChannelSink` (bufferisé, non bloquant) |
| `policy.go` | interface `Policy` (`Evaluate(ctx, toolName, params)`), `CELPolicy` + `CELRule{Name, Expression, ToolNames}` (cel-go), `PolicyChain` (premier échec arrête) |
| `gate.go` | `GateParams{DryRun, Confirmed}`, `ExtractGateParams(rawJSON)`, `NewWriteToolSet(names)`, `ShouldGateWithAuthorization(ctx, toolName, writeTools, gp, args, auth)`, `GateExecution(ctx, toolName, gp, args, auth) (context.Context, error)` (§4.5), `ErrGateRequired`, `DryRunGuidance` (texte de guidage exporté, ajouté aux résultats dry-run) |
| `classify.go` | classificateur d'argv (§4.5) : `CommandClass` (`CommandSafe`, `CommandGated` — la valeur zéro, donc tout ce qui n'est pas classé est gated), `ClassifyCommand(argv)`, `ClassifyPipeline(argvs)`, `SafeCommandNames()`, l'allowlist lecture seule et ses règles d'arguments par commande |
| `authorization.go` | interface `ExecutionAuthorizer` (`AuthorizeExecute(ctx, toolName, args) error` — DOIT dériver la décision d'un état serveur, jamais des args), `ErrExecutionNotAuthorized` (sentinelle fail-closed), `WithExecutionAuthorized(ctx, toolName)`, `ExecutionAuthorizedFor(ctx, toolName)` |
| `ownership.go` | `CheckOwnership(obj)` — détecte les annotations managed-by (ArgoCD, Helm, Flux, kubectl) et les owner references de contrôleurs |
| `blocklist.go` | helpers de blocklist de commandes robustes (outil shell) |

**Règles de la porte** (`ShouldGateWithAuthorization`), dans l'ordre :

1. Outil en lecture seule (absent de `writeTools`) → autorisé.
2. `DryRun` → autorisé (les aperçus sont sûrs ; voir le contrat `WriteToolNames`).
3. Ni l'un ni l'autre → `ErrGateRequired` (le modèle doit d'abord faire un dry-run).
4. `Confirmed` et `auth == nil` → `ErrExecutionNotAuthorized` (**fail closed**).
5. `Confirmed` et l.authorizer refuse → l'erreur de l.authorizer, enveloppée
   avec le nom de l'outil (`errors.Is`/`errors.As` préservés).
6. Sinon → autorisé.

### 4.2 `libs/toolkit/confirm` — seconde couche par outil

```go
confirm.RequireConfirmationCtx(ctx, toolName, dryRun, confirmed bool) error
confirm.RequireConfirmationForActionCtx(ctx, toolName, action string, confirmed bool) error
```

Chaque outil d'écriture appelle l'une d'elles en tête de son `Invoke`. Lors de
l'exécution (`dryRun=false, confirmed=true`), elles exigent de plus
`safety.ExecutionAuthorizedFor(ctx, toolName)` — ainsi un outil invoqué
**directement** (hors middleware) est aussi protégé. Défense en profondeur : même
si l'enveloppe middleware est contournée, l'outil lui-même refuse.

### 4.3 `components/middleware/safety` — le middleware adk

Un `adk.ChatModelAgentMiddleware` (embarque `*adk.BaseChatModelAgentMiddleware`)
enregistré sur `adk.ChatModelAgentConfig.Handlers` :

```go
type Config struct {
    WriteToolNames        []string                    // outils d'écriture (la porte s'applique)
    AuditSink             safety.AuditSink            // défaut LogSink ; reçoit TOUS les appels
    Policy                safety.Policy               // CEL ; évaluée pour TOUS les appels
    ExecutionAuthorizer   safety.ExecutionAuthorizer  // pilote l'exécution réelle ; nil ⇒ dry-run seul
    AllowModelConfirmation bool                       // échappatoire INSECURE (tests/sandwiches seulement)
    CheckOwnership        bool                        // réservé
}
```

Il enveloppe les quatre hooks d'appel d'outil (`WrapInvokableToolCall`,
`WrapStreamableToolCall`, `WrapEnhancedInvokableToolCall`,
`WrapEnhancedStreamableToolCall`) et laisse `WrapModel` traverser. Par appel :
**politique → porte → endpoint → audit** ; les résultats dry-run reçoivent
`DryRunGuidance` en annexe ; en cas d'autorisation il marque le ctx avec
`safety.WithExecutionAuthorized(ctx, toolName)` pour que la couche par outil
passe.

```mermaid
flowchart TD
    CALL["appel d'outil (args fournis par le modèle)"] --> POL{"Policy.Evaluate<br/>(tous les appels)"}
    POL -- refuse --> REJ["rejet + audit(rejected, policyPass=false)"]
    POL -- passe --> ISW{"outil d'écriture ?"}
    ISW -- non --> RUN["exécution + audit(read)"]
    ISW -- oui --> GP["ExtractGateParams<br/>{dryRun, confirmed}"]
    GP --> G{"ShouldGateWithAuthorization"}
    G -- "dryRun=true" --> DRY["exécution aperçu + DryRunGuidance<br/>audit(dry-run)"]
    G -- "ni l'un ni l'autre" --> GREJ["ErrGateRequired + audit(rejected)"]
    G -- "confirmed=true, pas d'authorizer" --> NA["ErrExecutionNotAuthorized (fail closed)"]
    G -- "confirmed=true, authorizer refuse" --> DENY["refus + audit(rejected)"]
    G -- "confirmed=true, authorizer autorise" --> MARK["ctx = WithExecutionAuthorized(ctx, toolName)"]
    MARK --> RUN2["exécution + audit(execute)"]
    RUN2 --> SECOND["confirm.RequireConfirmationCtx de l'outil<br/>revérifie ExecutionAuthorizedFor(ctx, toolName)"]
```

### 4.4 La frontière de confiance (pourquoi le LLM ne peut pas s'auto-approuver)

| Canal | Contrôlé par | Fiable comme autorisation ? |
|---|---|---|
| Arguments de l'outil (dont `confirmed=true`) | LLM | **Non** — `confirmed=true` ne fait que *déclencher* l'authorizer |
| Texte de conversation (« l'utilisateur a dit oui ») | LLM | **Non** — l'approbation n'est jamais lue dans le texte de la conversation |
| Décision de l'`ExecutionAuthorizer` | Application hôte (état serveur : store d'approbation, token signé, politique opérateur) | **Oui — la seule source d'approbation** |
| Grant `context.Context` | Serveur uniquement | Oui — le modèle ne peut pas écrire dans le ctx |

`AllowModelConfirmation` n'est délibérément **pas** utilisé dans les chemins de
production ; les serveurs MCP de `webcenter-fr/go-mcp-platform` ne le câblent pas du tout.

### 4.5 Porte conditionnelle pour `shell_exec` / `pipe_exec` (classification d'argv)

Traiter *chaque* commande comme mutative est inutilisable : un simple `ls`
exigerait un dry-run, un `confirmed=true` et une autorisation hôte, donc le
modèle contourne la porte au lieu de s'en servir. Depuis l'audit de sécurité du
2026-12-23 la porte est **conditionnelle** — les commandes prouvablement en
lecture seule s'exécutent directement, tout le reste conserve la porte complète
(règles 3–6 du §4.1).

**Pourquoi la classification par argv est saine.** Les deux backends exécutent
un vecteur d'argv directement : Kubernetes préfixe par
`"/usr/bin/env --chdir=<dir> --"`, Dagger utilise `WithExec` ; il n'y a pas de
shell. `>`, `|`, `;`, `&&`, `$(…)` et les backticks dans un argument sont du
*texte* d'argument, jamais des opérateurs : une commande en lecture seule ne
peut donc ni écrire un fichier, ni exécuter un autre programme, ni ouvrir une
socket via une syntaxe shell. Seules les commandes qui le font elles-mêmes
(`tee`, `-delete`, `sed -i`, `curl`, `git fetch`, …) sont dangereuses — et
toutes sont gated. Le `CheckBlocklist` (regex) reste appliqué à chaque
exécution en défense en profondeur ; ce n'est **pas** la frontière
d'autorisation.

**Allowlist** (`SafeCommandNames()`) — tout ce qui en est absent est
`CommandGated` par défaut :

| Groupe | Commandes | Règles d'arguments |
|---|---|---|
| lecteurs / filtres purs | `ls dir pwd cat tac head tail nl wc rev expand unexpand fold fmt column paste join comm cut tr diff cmp base64 hexdump od xxd strings jq echo printf yes true false sleep cal ncal which whereis type md5sum sha1sum sha256sum sha512sum file stat du df free uptime uname whoami id groups logname arch tty ps pgrep pidof grep egrep fgrep zcat bzcat xzcat gzcat` | aucune — inconditionnel |
| filtres capables d'écrire | `sort` (`-o`/`--output` gated), `uniq` (second opérande = SORTIE, gated), `tree` (`-o`/`--file` gated), `yq` (`-i`/`--inplace`/`--split-output` gated), `hostname` (un opérande ou `-F` change le hostname → gated) | gate les formes d'arguments qui écrivent un fichier ou mutent l'hôte |
| pager | `less more` | les deux backends tournent en `tty=false`, l'échappement shell interactif est donc inerte ; `less -o/-O/--log-file` (copie vers un fichier de log) et toute commande initiale `+cmd` (échappement shell `+!command`) sont en plus gated |
| `env` | | `env` nu uniquement (tout argument exécute une commande ou pose une variable) |
| `printenv` | | gated si un nom demandé ressemble à un identifiant (`redact.IsSensitiveKey`) |
| `find` | | gated sur `-delete -exec -execdir -ok -okdir -fprint -fprint0 -fls -fprintf` |
| `sed` | | analyse conservatrice par segment : gated sur `-i`/`--in-place`, sur les scripts lus depuis un fichier (`-f`), sur la commande d'écriture `w`/`W` sous toutes ses formes (`w file`, `wfile`, `s/a/b/wfile`, n'importe quel délimiteur) et sur la commande `e` / le drapeau `s///e` de GNU sed (exécution shell). Seuls les scripts `s`/`y` simples avec des drapeaux lecture seule (`[0-9gGpPiImM]`) et un petit jeu de commandes lecture seule (`p P d D n N g G h H x z = l F q b t T :`) sont sûrs |
| `tar` | | sûr uniquement en mode list et en create-vers-stdout (`-f -`) ; un create avec une vraie cible `-f` écrit un fichier et est gated, tout comme `--checkpoint-action`, `--use-compress-program`, `-I`, `--rmt-command` et `--rsh-command` (ils exécutent des programmes) |
| `rg` | | gated sur `--pre` / `--pre-glob` (exécute un préprocesseur) |
| `top` | | sûr uniquement en `-b`/`--batch-mode` avec un `--iterations` borné |
| `git` | | sous-commandes lecture seule uniquement (`status diff log show ls-files blame rev-parse describe shortlog grep cat-file rev-list count-objects name-rev merge-base verify-tag whatchanged`) plus `remote -v`, `branch`/`tag` en listing seul (nus ou motifs `--list` ; un nom nu crée une référence → gated) et `config --get*` ; `git grep -O/--open-files-in-pager` exécute le pager → gated — `fetch` écrit `.git` et reste gated |

`argv[0]` peut être un nom nu ou un chemin absolu dans les répertoires système
de confiance (`/bin/`, `/usr/bin/`, `/sbin/`, `/usr/sbin/`, `/usr/local/bin/`).
Tout le reste (`./ls`, `/workspace/ls`, `/usr/bin/x/y`) est gated : le modèle
aurait pu y placer le binaire.

**`GateExecution`** (`libs/toolkit/safety/gate.go`) est le helper appelé par les
deux outils pour un appel gated, dans l'ordre :

1. `gp.DryRun` → autorisé (un aperçu ne touche jamais au monde).
2. pas `gp.Confirmed` → `ErrGateRequired`.
3. `ExecutionAuthorizedFor(ctx, toolName)` → déjà accordé, autorisé.
4. exécution réelle : `auth == nil` ⇒ `ErrExecutionNotAuthorized` (**fail
   closed**) ; l'authorizer refuse ⇒ son erreur, enveloppée avec le nom de
   l'outil ; il autorise ⇒ `ctx = WithExecutionAuthorized(ctx, toolName)`.

Il reçoit le `json.RawMessage` complet des paramètres, donc l'authorizer hôte
voit l'argv / le pipeline exact — les approbations doivent être liées à ce hash,
plus l'identifiant d'appel et un TTL court.

**Contrat de porte conditionnelle.** `shell_exec` et `pipe_exec` ne figurent
plus dans `WriteToolNames()` : le middleware ne gate que ce qu'un outil déclare
comme write tool, et ces deux-là décident désormais par appel. Ils se gatent
eux-mêmes **après** la blocklist et **avant** le premier effet de bord :

* `shell_exec` : `ClassifyCommand(params.Command)` — `CommandSafe` s'exécute,
  sinon `GateExecution(ctx, "shell_exec", …)`.
* `pipe_exec` : `ClassifyPipeline(steps)` — le pipeline est gated dès qu'**au
  moins une étape** l'est (worst-of) ; une étape capable d'écrire est en plus
  vérifiée via `ExecutionAuthorizedFor(ctx, "pipe_exec")`, si bien qu'une seule
  approbation couvre tout le pipeline une seule fois et qu'aucune étape n'est
  rétrogradée silencieusement.

```mermaid
flowchart TD
    CALL["appel shell_exec / pipe_exec"] --> MW["middleware : audit + Policy.Evaluate (tous les appels)"]
    MW --> CLS{"ClassifyCommand /<br/>ClassifyPipeline"}
    CLS -- safe --> RUN["exécution + audit(read)"]
    CLS -- gated --> DRY{"dryRun ?"}
    DRY -- oui --> PREV["aperçu : class=... , confirmationRequired=true<br/>audit(dry-run)"]
    DRY -- non --> CONF{"confirmed ?"}
    CONF -- non --> REQ["ErrGateRequired"]
    CONF -- oui --> AUTH{"ExecutionAuthorizer<br/>(nil ⇒ fail closed)"}
    AUTH -- "refus" --> NA["ErrExecutionNotAuthorized"]
    AUTH -- "accord" --> MARK["ctx = WithExecutionAuthorized(ctx, toolName)"]
    MARK --> RUN2["exécution + audit(execute)"]
```

Responsabilités de l'hôte : câbler `Config.ExecutionAuthorizer` (un authorizer
`nil` signifie « dry-run seulement »), lier une approbation au hash des args +
identifiant d'appel avec un TTL court, et auditer les refus. Le classificateur
décide *quel appel exige un humain* ; il n'est jamais l'approbation.

---

## 5. Mémoire conversationnelle (historique) — `components/memory`

Stockage conversationnel inter-requêtes, indépendant d'adk (sauf `runner`).

### 5.1 Cœur — `memory.go`, `conversation.go`, `markers.go`

```go
type Memory interface {
    GetConversation(userId, id string, createIfNotExist bool) (Conversation, error)
    ListConversations(userId string) ([]string, error)
    DeleteConversation(userId, id string) error
}
type Conversation interface {
    Append(msg *schema.Message)
    GetFullMessages() []*schema.Message
    GetMessages() []*schema.Message
    Load() error
    Save(msg *schema.Message) error
    AppendSummary(summary *schema.Message)
    GetWindow(budget int) []*schema.Message
    CountTokens() int
    LastSummaryIndex() int
    GetActivities() []json.RawMessage
    SetActivities(raw []json.RawMessage)
    GetUpdatedAt() string
}
```

- **Fenêtrage :** `SelectWindow(msgs, count, budget, maxWindowTokens)` — retourne
  `[dernier résumé + messages suivants]` borné par un budget de tokens ;
  élagage par recherche binaire (O(log N) appels de comptage) ; préserve toujours
  le résumé initial et le dernier message.
- **Marqueurs** (marqueurs booléens `Extra`) : `SummaryMarkerKey`
  (`IsSummary`/`NewSummaryMessage`), `IncompleteMarkerKey`
  (`MarkIncomplete`/`IsIncomplete` — génération interrompue),
  `EphemeralMarkerKey` (`NewEphemeralMessage`/`IsEphemeral` — streamé mais jamais
  persisté).
- `TokenCounter` = alias de `libs/counter.TokenCounter`
  (`DefaultTokenCounter` ≈ 4 caractères/token).

### 5.2 Backends

- **`memory/file`** — `memory.Memory` fichier JSONL ; un fichier par conversation
  à `<dir>/<userId>/<id>.jsonl`, activités dans un fichier `.activities` voisin.
  `FileMemoryConfig{Dir, MaxWindowSize, TokenCounter, MaxWindowTokens}`.
- **`memory/opensearch`** — `memory.Memory` backed OpenSearch ; un document par
  conversation, ID de doc `{userId}:{conversationId}`, upsert du document
  complet à chaque `Append`, création auto de l'index. `Config{URLs, Username,
  Password, TLSSkipVerify, IndexName, MaxWindowSize, MaxWindowTokens,
  TokenCounter}`. Utilise `libs/toolkit/osclient.New`.

**Durcissement contre le path traversal (SEC-009).** Les deux identifiants
viennent d'appelants non fiables (une API HTTP, un argument d'outil LLM) et
servent de segments de chemin ; chaque backend les valide donc via
`memory.ValidateIDSegment(kind, value)` **avant tout accès fichier ou réseau**.
Rejetés : `""`, `.`, `..`, toute sous-chaîne `..`, `/` et `\`, les chemins
absolus, les caractères NUL/de contrôle, et les valeurs de plus de
`MaxIDLength` (128 octets). `FileMemory` ouvre en plus son répertoire une fois
avec `os.OpenRoot` et effectue toutes ses opérations via ce `*os.Root`
(`root.Stat/MkdirAll/WriteFile/OpenFile/ReadFile/Remove`, et
`fs.ReadDir(root.FS(), userDir)` pour les listings) : même un lien symbolique
planté dans le répertoire d'un tenant ne peut pas sortir de la racine. Les
chemins des fichiers de conversation sont stockés *relativement à la racine*
(`<userId>/<id>.jsonl`).

### 5.3 Cycle de vie de session — `memory/session`

```go
type Config struct {
    Memory            memory.Memory          // requis
    Summarizer        Summarizer             // = libs/summarizer.Summarizer
    CondenseThreshold int                    // seuil de tokens pour la condensation
    WindowBudget      int
    TokenCounter      memory.TokenCounter
}
sm, _ := session.NewSessionManager(cfg)
turn, _ := sm.BeginTurn(userId, conversationId, userMsg)   // verrouille la session (ref-counted)
msgs := turn.Window(budget)                                // [dernier résumé + tail]
condensed, _ := turn.Condense(ctx)                         // résumé ancré optionnel au seuil
// ... exécuter l'agent ...
turn.CommitAssistant(assistantMsg)                         // persiste user + réponse, libère le verrou
turn.Discard()                                             // abandonne le message utilisateur en attente
```

`BeginTurn`, `ListConversations` et `DeleteConversation` appellent
`memory.ValidateIDSegment` sur les deux identifiants avant de déléguer au
store : les backends non fichiers (OpenSearch, …) sont protégés exactement
comme `FileMemory`.

`Turn` est l'unité de travail entre deux requêtes : `BeginTurn → [Condense] →
Window → exécution agent → CommitAssistant | Discard`. La condensation est
**non destructive** (message résumé ancré avec `SummaryMarkerKey`), interopérable
avec `contextopt` (`trimBeforeLastSummary`).

### 5.4 Pont adk — `memory/runner`

```go
type Config struct {
    Turn       *session.Turn                        // requis ; le pont en prend possession
    Iterator   *adk.AsyncIterator[*adk.AgentEvent]  // requis ;来自 adk.Runner.Run
    Predicate  MessagePredicate                     // défaut : assistant uniquement
    OnError    func(err error) *schema.Message      // notice éphémère (streamée, non persistée)
    OnSkip     func(event *adk.AgentEvent)           // observateur debug/trace
    BufferSize int                                  // défaut 1000
}
stream, _ := runner.Run(cfg)   // *schema.StreamReader[*schema.Message] à transmettre au client
```

`Run` scinde l'itérateur d'événements adk sur un stream dupliqué
(`schema.Pipe` + `Copy(2)`) : un goroutine **proxy** streame les messages
assistant sélectionnés vers l'appelant ; un goroutine **persistence** draine la
seconde copie, concatène la réponse complète (`schema.ConcatMessages`), et la
valide via le `Turn`. Garanties :

- **no-dangling-user :** si aucun contenu assistant n'est produit, le tour est
  `Discard()`é (le message utilisateur en attente n'est jamais persisté seul).
- **incomplete :** une erreur d'itérateur ou un stream tronqué marque la réponse
  validée avec `memory.MarkIncomplete`.
- **ephemeral :** les notices `OnError` (`memory.NewEphemeralMessage`) sont
  streamées mais non persistées ; les messages d'appel d'outil sont exclus de la
  persistance.
- L'exécution est pilotée sous `context.Background()` pour qu'une déconnexion
  client n'aborte ni la génération ni la persistance.

Prédicats : `runner.Role(schema.Assistant)`, `runner.AgentRole(name, role)`,
`runner.And/Or/Not(...)`.

```mermaid
sequenceDiagram
    participant App as Application
    participant SM as session.SessionManager
    participant R as adk.Runner
    participant BR as memory/runner (pont)
    participant T as session.Turn
    App->>SM: BeginTurn(userId, convId, userMsg)
    SM-->>App: Turn (verrouillé)
    App->>T: Window(budget) / Condense(ctx)
    App->>R: Run(messages)
    R-->>App: AsyncIterator[AgentEvent]
    App->>BR: runner.Run({Turn, Iterator})
    par proxy (stream vers le client)
        BR-->>App: StreamReader[Message] chunks
    and persist
        BR->>T: CommitAssistant(réponse concaténée) / Discard()
    end
```

---

## 6. Compaction de contexte — `components/middleware/contextopt` + `libs/contentcomp`

Garde les historiques longs sous la fenêtre de contexte du modèle. L'`Optimizer`
central est **pur** (pas de LLM, pas d'I/O) ; l'accès LLM n'entre que via le
`Summarizer` optionnel.

### 6.1 `contextopt.Optimizer`

```go
type Config struct {
    ContextLimit          int                     // fenêtre de contexte totale du modèle (tokens)
    MaxInputTokens        int                     // >0 prend le pas sur ContextLimit-ReservedTokens
    ReservedTokens        int                     // tampon de sortie, défaut 20_000
    TailTurns             int                     // tours les plus récents préservés verbatim, défaut 2
    PreserveRecentTokens  int                     // budget de tokens du tail, défaut clamp(usable*0.25, 2k, 8k)
    PruneToolOutputs      bool
    PruneProtectTokens    int                     // fenêtre récente protégée, défaut 40_000
    PruneMinimum          int                     // min de tokens éligibles avant élagage, défaut 20_000
    ToolOutputMaxChars    int                     // défaut 2_000
    ProtectedTools        []string                // jamais élagués
    TokenCounter          memory.TokenCounter     // défaut memory.DefaultTokenCounter
    Summarizer            Summarizer              // compaction LLM au dépassement ; nil désactive
    Backend               contentcomp.Store       // élagage réversible (offload content-addressed)
    ContentCompressors    []contentcomp.Compressor // déterministes, appliqués avant troncature
    VolatileCheck         bool                    // détection warn-only de tokens volatils
    VolatileObserver      func(context.Context, VolatileFinding)
    VerbositySteer        string                  // ajouté au premier message système (cache-safe)
}
opt, _ := contextopt.NewOptimizer(cfg)
msgs, _ := opt.Optimize(ctx, msgs)
overflow := opt.IsOverflow(msgs)
orig, _ := opt.RestorePruned(ctx, prunedMsg)
```

Pipeline (`Optimize`), du moins cher au plus cher :

1. **trim** de tout ce qui précède le dernier résumé (`trimBeforeLastSummary`) ;
2. **volatile check** (warn-only : timestamps ISO-8601, UUIDs, champs `*_id` dans
   le préfixe mis en cache) ;
3. **compression lossless** des sorties d'outils (`ContentCompressors`) ;
4. **prune** des sorties d'outils périmées au-delà de la fenêtre protégée
   (réversible quand `Backend` est défini — original offloadé, handle dans
   `Extra[PruneRefKey]`) ;
5. **au dépassement avec un Summarizer :** remplacer la tête résumable par un
   résumé ancré (`memory.NewSummaryMessage`) et garder le tail verbatim ;
6. **verbosity steer** (append-only sur le premier message système).

Marqueurs : `PruneMarkerKey`, `PruneRefKey`, `CompressedMarkerKey` (idempotence
d'un tour à l'autre). Ne mute jamais les messages d'entrée (clone seulement ceux
modifiés).

### 6.2 Deux surfaces sur le même optimiseur

- **`contextopt.Middleware`** — un `adk.ChatModelAgentMiddleware` réécrivant
  `state.Messages` dans `BeforeModelRewriteState` (intra-run, à chaque appel
  modèle).
- **`contextopt.ChatModel` / `contextopt.ToolCallingChatModel`** — décorateurs
  `model.BaseChatModel` optimisant l'entrée avant `Generate`/`Stream` (niveau
  compose, portable hors adk).

### 6.3 `libs/contentcomp` — compresseurs déterministes

```go
type Ref struct { Key string; Size int }              // handle content-addressed
type Store interface { Put(ctx, content string) (Ref, error); Get(ctx, Ref) (string, error) }
type Compressor interface { Name() string; Compress(ctx, content string) (out string, changed bool, err error) }
contentcomp.NewMemoryStore()                          // Store en mémoire
```

Contraintes de conception : **déterminisme** (fonctions pures, préfixe de cache
prompt byte-stable) et **réversibilité** (les réductions avec perte déplacent les
octets originaux derrière un `Ref`/`Store`, ne les jettent jamais).

- **`jsoncrush`** — crush lossless de tableaux JSON d'objets : remonte les clés
  communes à toutes les lignes dans un bloc `_defaults` partagé ; étage lossy
  optionnel offloadant les colonnes haute entropie derrière des handles Store.
  `Crush`, `Expand`, `ExpandWithStore`, `IsCrushed`, `NewCompressor()`.
- **`shellout`** — compaction déclarative par table de motifs des sorties
  bruyantes CLI/log/diff (barres de progression, redraws CR, runs de lignes
  vides, lignes répétées) ; le contenu non reconnu passe octet par octet.
  `Compress`, `NewCompressor()`, `DefaultPatterns()`.

### 6.4 `libs/summarizer` — abstraction de résumé

```go
type Summarizer interface {
    Summarize(ctx context.Context, history []*schema.Message, previousSummary string) (string, error)
}
type SummarizerFunc func(...) // adaptateur
```

`contextopt.NewModelSummarizer(model, opts...)` construit un `Summarizer` adossé
à un LLM (template embarqué `prompts/summary_template.md`) ;
`session.Summarizer` et `contextopt.Summarizer` sont des alias de la même
interface, donc une instance alimente les deux. **Invariant anti-double-coût :**
partager le même `TokenCounter` entre `session.Config`, le store mémoire et le
middleware contextopt, et garder `WindowBudget ≤` la fenêtre utilisable du
middleware.

```mermaid
flowchart LR
    H["history []*schema.Message"] --> TRIM["trim avant le dernier résumé"]
    TRIM --> VOL["volatile check (warn-only)"]
    VOL --> COMP["compresseurs de contenu<br/>(jsoncrush, shellout)"]
    COMP --> PRUNE{"PruneToolOutputs ?"}
    PRUNE -- oui --> P["élagage des sorties d'outils périmées<br/>(réversible via Backend)"]
    PRUNE -- non --> OV{"IsOverflow ?"}
    P --> OV
    OV -- non --> STEER["verbosity steer → modèle"]
    OV -- "oui + Summarizer" --> SUM["résumé LLM de la tête<br/>+ résumé ancré + tail verbatim"]
    SUM --> STEER
    OV -- "oui, pas de Summarizer" --> STEER
```

---

### 6.5 Déport immédiat et compaction ultérieure

Deux problèmes distincts partagent le même store :

| Couche | Déclencheur | Effet |
|---|---|---|
| `workspace.NewOffloadMiddleware` (`adk/middlewares/reduction` amont) | juste après le retour d'un outil | un résultat au-dessus de `MaxInlineBytes` est écrit dans `outputs/trunc/<tool>/<hash>.txt` et remplacé par un aperçu borné et le chemin relatif |
| `contextopt` (cette section) | avant l'appel modèle suivant, quand la fenêtre est sous pression | compresse et élague l'historique ; avec `Config.Backend` l'original reste dans `content/sha256/<hex>` et se récupère via `RestorePruned` |

L'offload répond à « ce résultat unique est trop gros à transporter » ; la
compaction répond à « l'historique accumulé ne tient plus ». Conserver les deux,
en laissant la phase `clear` historique de reduction désactivée
(`SkipClear: true`), évite deux politiques d'élagage concurrentes. L'élagage
reste réversible parce que le même `workspace.Store` satisfait
`contentcomp.Store`.

```mermaid
flowchart LR
    T["résultat d'outil"] --> R{"reduction<br/>len > MaxInlineBytes ?"}
    R -->|non| INLINE["garder en ligne"]
    R -->|oui| SPILL["Store.Write<br/>outputs/trunc/..." ]
    SPILL --> PREVIEW["aperçu + chemin relatif"]
    INLINE --> H["historique"]
    PREVIEW --> H
    H --> C{"contextopt<br/>pression de fenêtre ?"}
    C -->|non| MODEL["appel modèle"]
    C -->|oui| PRUNE["compression / élagage<br/>Store.Put content/sha256/..."]
    PRUNE --> MODEL
    MODEL --> FR["file_read(chemin, plage de lignes)"]
    FR --> H
```

## 7. Économies de coûts & observabilité

### 7.1 `callbacks/activity` — le flux d'activité live

Un bus d'événements typés style Kilocode faisant le pont entre le cycle de vie
des composants eino et un flux d'événements transport-agnostic (fan-out vers des
UI en SSE ou autre). Trois couches :

1. **Modèle d'événement** (`event.go`) — `Event{ID, SessionID, Type, Agent,
   Timestamp, Data}` plus le catalogue de payloads typés : `step.started/ended/failed`,
   `agent.switched`, `model.switched`, `prompted`, `text.started/delta/ended`,
   `reasoning.started/delta/ended`, `tool.input.started/delta/ended`,
   `tool.called/progress/success/failed`, `retried`, `compaction.started/delta/ended`,
   `session.ended`. Payloads notables : `StepEnded{Finish, Cost, Tokens, Estimated}`,
   `Tokens{Input, Output, Reasoning, Cache{Read, Write}}`,
   `SessionEnded{Duration, Cost, Steps, Tools}`. `MarshalSSEData(e)` rend le
   corps `data:` SSE (fusionne la clé `agent` dans le payload).
2. **Bus** (`bus.go`) — fan-out en mémoire par session avec tampon circulaire
   borné pour le rejeu `Last-Event-ID` :
   ```go
   type Bus interface {
       Publish(ctx context.Context, e Event)
       Subscribe(ctx context.Context, sessionID, lastEventID string) (<-chan Event, func())
       Replay(sessionID string) ([]Event, error)
       Close() error
   }
   // Config{BufferSize(256), SubscriberQueueSize(64), SlowPolicy(DropEvent|DropSubscriber), MaxSessions(4096), Clock}
   // HasSubscribers(sessionID) bool  (SubscriberCounter)
   ```
3. **Producteur** (`handler.go`) — `Handler` implémente `callbacks.Handler` +
   `callbacks.TimingChecker`, traduisant le cycle de vie modèle/outil en
   événements : `OnStart/OnEnd/OnError/OnStartWithStreamInput/OnEndWithStreamOutput`
   + `Needed` (saute les timings de stream coûteux quand le bus n'a pas
   d'abonnés).
   ```go
   type Pricer interface { Cost(model string, t Tokens) float64 }
   type TokenCounter func(msgs []*schema.Message) int
   h := activity.NewHandlerWithConfig(bus, activity.WithPricer(pricer), activity.WithTokenCounter(tc))
   callbacks.AppendGlobalHandlers(h)            // ou compose.WithCallbacks(h)
   ```
   Streaming : deltas de texte, deltas de raisonnement (started/delta/ended avec
   un `ReasoningID`), deltas d'entrée d'outil (avec un `CallID`), fin d'étape
   avec finish reason + usage + coût. Quand la gateway ne reporte pas d'usage,
   le fallback `TokenCounter` estime les tokens (marqués `Estimated: true`).
   La comptabilité du cache circule de bout en bout :
   `usage.PromptTokenDetails.CacheWriteTokens` (fournisseur) → `convUsage` →
   `Tokens.Cache.Write` → `Pricer.Cost` (tarif d'écriture de cache) → totaux et
   métriques `libs/costtrack`. Les deux compteurs de cache proviennent uniquement
   du fournisseur : si les détails d'usage sont absents ils restent à `0`, et le
   fallback `TokenCounter` n'invente jamais de valeurs de cache.
   L'attribution session/agent vient du contexte : `activity.WithSession(ctx, id)`,
   `activity.WithAgent(ctx, name)`, `activity.WithAgentMeta(ctx, AgentMeta{Name, Model, Description})`
   (voir `middleware/agentattr`).

**Cost-saver** (`costsaver.go`) : à la fin de session, `SessionSummarizer` rejoue
le bus en un `SessionSummary{Duration, TotalCost, TotalTokens, Steps, ToolsCalled,
TextOutput, ReasoningContent, FinishReasons, HadFailures}` ;
`CompositeComplexityAnalyzer` tente une analyse LLM (`ComplexityAnalyzer`,
prompt embarqué) et retombe sur une formule (`FallbackComplexityAnalyzer` :
facteurs tokens/outil/étape, ×0.8 en cas d'échecs, plancher zéro sans outils) →
`ComplexityAnalysis{ComplexityRatio, HumanTimeSavedSeconds, MoneySavedUSD}`.

**Sous-package `sse/` :** adaptateur SSE Hertz (`sse.NewHandler(cfg)` →
`app.HandlerFunc`) fan-out d'un `Bus` en `text/event-stream` (session depuis un
paramètre de requête, rejeu `Last-Event-ID`, heartbeats). Le seul package dépendant
d'un framework web.

**Sous-package `metrics/` :** collecteur Prometheus optionnel consommant les
événements `step.ended` (`llm_tokens_total`, `llm_cost_usd_total`, variantes
économies/composants, jauges cost-saver).

### 7.2 `libs/costtrack` — la façade de coût

```go
type Config struct {
    Bus             activity.Bus
    Resolve         modelsdev.NameResolver
    CatalogHolder   *atomic.Pointer[modelsdev.Catalog]
    PricingProvider string                              // requis
    TokenCounter    activity.TokenCounter               // défaut counter.DefaultTokenCounter
    Savings         activity.ComplexityAnalyzerConfig
    TerminalTypes   []activity.Type                     // défaut {"answer.ended", "question"}
    Registry        prometheus.Registerer               // défaut : registre privé
    Recorder        Recorder                            // défaut : PrometheusRecorder
}
tracker, _ := costtrack.NewTracker(ctx, cfg)
callbacks.AppendGlobalHandlers(tracker.ActivityHandler())   // le activity.Handler
tracker.Watch(ctx, sessionID)                               // goroutine par session
snap := tracker.Snapshot(sessionID)                         // totaux temps réel par session + globaux
http.Handle("/metrics", tracker.PrometheusHandler())
```

`Recorder` abstrait le backend de métriques (nil-receiver safe) ; le
`PrometheusRecorder` par défaut enregistre `agent_tasks_total`,
`agent_task_cost_usd`, `llm_compactions_total`, `llm_realtime_cost_usd`,
`human_savings_usd_total`, `llm_cost_savings_usd_total`,
`llm_cost_usd_by_component_total` plus les `metrics.Collector` /
`metrics.CostSaverCollector`. `Watch` agrège les totaux temps réel par session,
et à l'événement terminal publie un `session.ended` synthétique (pour déclencher
le cost-saver) et enregistre les métriques de tâche.

### 7.3 `libs/counter` & `libs/modelsdev`

- **`counter`** : `TokenCounter func(msgs []*schema.Message) int` ;
  `DefaultTokenCounter` ≈ len(content)/4 (heuristique, compte aussi les arguments
  d'appels d'outils). Utilisé comme fallback partout où l'usage manque.
- **`modelsdev`** : le catalogue [models.dev](https://models.dev) — limites de
  contexte/sortie par modèle et coût en USD par million de tokens.
  `Load(ctx, LoadOptions)` récupère `api.json` (retombe sur le snapshot embarqué ;
  n'échoue jamais). `CatalogPricer{Catalog, Resolve}` implémente
  `activity.Pricer` : `Cost(gatewayModel, tokens)` et
  `Breakdown(...) (CostBreakdown{Input, Output, CacheRead, CacheWrite, Total, Savings}, ok)`.
  `NameResolver` mappe les noms de modèles gateway → `(provider, id)` ; les
  modèles inconnus donnent `ok=false` (ne devine jamais). `Catalog.Limits` /
  `Catalog.Usage` sont des helpers de requête pour les déclencheurs de compaction.

### 7.4 `callbacks/log` & `callbacks/oteltrace`

- **`callbacks/log`** — `callbacks.Handler` journalisant le cycle de vie via
  logrus avec champs structurés (`component`, `component_name`,
  `component_type`, `agent`) ; les entrées chat-model ajoutent
  `content`/`reasoning`/`finish_reason`/usage de tokens ; les entrées outil
  ajoutent `input`/`output` ; contenu tronqué (`maxContentLen=500`,
  `maxInputLen=2000`).
- **`callbacks/oteltrace`** — `callbacks.Handler` + `TimingChecker` enregistrant
  des spans OpenTelemetry : `chat_model.generate` (INTERNAL ;
  `gen_ai.request.model`, `gen_ai.usage.*`, `gen_ai.response.finish_reason`) et
  `tool.<name>` (CLIENT ; `tool.name`) ; erreurs via `RecordError` +
  `codes.Error` ; I/O d'outils masquées par défaut.
  `Config{TracerProvider, TracerName, SpanKindClient, IncludeToolIO, MaxSpanIO}`.
  Lit `activity.AgentFromContext`/`SessionFromContext` pour les attributs
  `agent`/`session.id`.

### 7.5 `libs/otelmetrics` — scope de métriques OTel

Enveloppe fine sur le `MeterProvider` global : `NewScope(ctx, *Config)` →
`Scope` avec instruments nil-receiver-safe `FloatCounter`, `IntCounter`,
`Histogram`, `Gauge` (observable, adossé à un store thread-safe), plus
`Attrs(kv ...string)`. Les composants embarquent un `*Scope` et enregistrent des
métriques qui remontent à l'exportateur de l'application hôte.

```mermaid
flowchart LR
    RUN["exécution adk / graphe compose"] --> CB["callbacks.Handler(s)"]
    CB --> ACT["activity.Handler → activity.Bus"]
    CB --> LOG["log.Handler"]
    CB --> OT["oteltrace.Handler"]
    ACT --> SSE["adaptateur sse (Hertz)"]
    ACT --> MColl["activity/metrics (Prometheus)"]
    ACT --> COST["costtrack.Tracker<br/>(pricer + snapshots + économies)"]
    COST --> PROM["/metrics (Prometheus)"]
    COST --> SNAP["Snapshot(sessionID) temps réel"]
    ATTR["middleware/agentattr<br/>WithAgentMeta"] -.-> CB
```

---

## 8. Agent de mémoire long terme — `components/agent/memory`

Un **décorateur** `adk.Agent` ajoutant la mémoire long terme autour d'un agent
interne :

- **Avant chaque tour :** récupère les mémoires pertinentes depuis un
  `MemoryStore` (BM25/kNN via `indexer`/`retriever` d'eino) et les injecte dans
  le prompt système comme message de contexte marqué (`NewMemoryContextMessage` /
  `MemoryContextMarkerKey`).
- **Après chaque tour :** un `Extractor` LLM extrait les mémoires structurées de
  l'échange et les persiste (IDs déterministes `sha256(category+content)[:32]` ⇒
  réapprendre écrase au lieu de dupliquer).
- **`Maintainer` en arrière-plan :** clustering Jaccard + fusion LLM optionnelle
  pour la compaction, et nettoyage basé sur l'âge.
- **`EndSession` :** compacte les mémoires de portée session en résumés.

```go
type Config struct {
    InnerAgent             adk.Agent          // requis
    Store                  MemoryStore
    Model                  model.BaseChatModel // pour l'extraction
    UserID, SessionID      string              // défauts ; surchargés par adk.AddSessionValue
    AutoExtract            bool                // défaut true quand Store+Model définis
    MaintenanceInterval    time.Duration       // 0 désactive le maintainer arrière-plan
    MaxAge                 time.Duration       // horizon de nettoyage
    MaxMemoriesPerRetrieve int                 // défaut 5
    MaxQueryChars          int
    SystemPromptPrefix     string
    Trace                  TraceConfig         // extraction basée sur la trace (opt-in)
    ExtractTimeout         time.Duration       // défaut 30s
    AsyncExtract           bool
    RetrieveTopK           int
    QueryMessageFilter     func(*schema.Message) bool
    ShouldRetrieve         func(ctx) bool
    ShouldExtract          func(ctx) bool
}
agent, _ := memory.NewAgent(ctx, cfg)
agent.SetUserID(...) / agent.SetSessionID(...)
agent.EndSession(ctx)
```

- **`Extractor`** : `Extract(ctx, userContent, assistantContent) []ExtractionResult`,
  `ExtractTrace(ctx, userContent, renderedTrace)`, `Summarize(...)`.
  `ExtractionResult{Content, Category, Source, Confidence, Scope}` — résultats
  filtrés à `Confidence >= 0.7`.
- **Catégories :** `fact`, `preference`, `learning`, `summary`, `procedure`
  (savoir-faire opérationnel réutilisable, surfacé en premier à la récupération).
  **Sources :** `user`, `assistant`, `observation`, `session`.
- **`MemoryStore`** : `indexer.Indexer` + `retriever.Retriever` + `Delete`,
  `DeleteByFilter`, `List`, `Count`. Backends : `agent/memory/file` (JSONL) et
  `agent/memory/opensearch` (BM25 + kNN optionnel).
- **`Entry`** ⇄ `schema.Document` (`ToDocument` / `EntryFromDocument`) ; le scope
  est replié dans le contenu pour que BM25 le voie, et gardé en métadonnée.
- **Mode trace** (`trace.go`) : `RunTrace []TraceStep{Kind: assistant_text |
  tool_call | tool_result | terminal_answer, Agent, Name, Text}` ;
  `RenderTrace(trace, TraceConfig)` (borné, rédaction, élagage par priorité de
  conservation) ; `TerminalTools` mappe les noms d'outils → le champ d'argument
  portant la réponse finale.

L'agent surveille l'itérateur d'événements du run interne
(`adk.AsyncIterator`), copie les streams (`Copy(2)`) pour à la fois transmettre
et enregistrer, concatène les chunks par tour (`schema.ConcatMessages`), et extrait
après la fermeture du run (synchrone par défaut, `AsyncExtract` opt-in, détaché
du ctx du run pour que les runs annulés soient quand même appris).

```mermaid
flowchart TB
    IN["adk.AgentInput"] --> RET["store.Retrieve(userQuery)<br/>(top-K, scoped user)"]
    RET --> ENR["injection du message de contexte mémoire<br/>dans le prompt système"]
    ENR --> INNER["exécution de l'agent interne"]
    INNER --> MON["surveillance du flux d'événements<br/>(copie des streams, enregistrement de la trace)"]
    MON --> EXT{"AutoExtract ?"}
    EXT -- oui --> EX["Extractor.Extract / ExtractTrace (LLM)"]
    EX --> ST["store.Store (IDs déterministes)"]
    EXT -- non --> END((fin))
    ST --> END
    MAINT["Maintainer (arrière-plan)<br/>cluster Jaccard → fusion LLM → nettoyage"] -.-> ST
```

---

## 9. Autres agents — `components/agent/profilesupervisor`

`NewProfileSupervisor(ctx, *SupervisorConfig)` construit un **agent superviseur de
profils** : un sous-agent `adk.ChatModelAgent` par profil de projet détecté
(golang/node/python/java/rust/php), chacun adossé à un outil
`components/tool/shell` configuré avec l'image OCI de base du profil, exposé à un
ChatModelAgent `profile_supervisor` de premier niveau sous forme d'outils
`adk.NewAgentTool`. Le superviseur sélectionne dynamiquement le bon sous-agent
spécifique au langage par tâche (`EmitInternalEvents: true`). Attache
optionnellement `components/middleware/safety` au superviseur et à chaque
sous-agent (outils d'écriture = `shell.WriteToolNames()` par défaut).

Le superviseur choisit une image Dagger par profil et transmet `NetworkPolicy` :
il épingle donc `Backend: shell.BackendDagger` à la fois dans les configurations
shell par profil et dans son propre check de santé. Le défaut Kubernetes du
composant shell ne change donc pas son comportement, et aucune migration de
configuration du superviseur n'est nécessaire.

```go
type SupervisorConfig struct {
    Model        model.BaseChatModel     // requis
    Workdir      string                  // requis
    NetworkPolicy *egress.Policy         // garde SSRF pour les sandboxes shell
    Profiles     []profile.Profile       // auto-détectés si vide
    Resolver     *profile.Resolver
    SafetyCfg    *safety.Config          // porte optionnelle
    SystemPrompt string
}
```

---

## 10. `libs/toolkit` — helpers partagés

| Package | Rôle | Symboles clés |
|---|---|---|
| `validate` | wrapper partagé de go-playground/validator ; messages LLM-friendly | `Struct(s any) error` |
| `checkup` | types de résultat de probe connectivité/RBAC ; chaque composant fournit `Check()` | `Result{Component, Instance, Status, Error, Message}`, `Results`, `StatusOK/Error/Limited`, `DependencyFailed`, `Merge`, `OK()`, `JSON()` |
| `safety` | primitives de sûreté (§4.1, §4.5) | `ShouldGateWithAuthorization`, `GateExecution`, `ClassifyCommand`, `ClassifyPipeline`, `CommandSafe`/`CommandGated`, `SafeCommandNames`, `ExecutionAuthorizer`, `WithExecutionAuthorized`, `ExecutionAuthorizedFor`, `AuditSink`, `CELPolicy`, `CheckOwnership` |
| `confirm` | porte de confirmation par outil (§4.2) | `RequireConfirmationCtx`, `RequireConfirmationForActionCtx` |
| `toolutil` | helpers d'outils partagés | `NotFoundError(kind, name, known)`, `CloseMatches(name, known, limit)`, `NotFoundWithCandidatesError(kind, name, scope, candidates, searched, nextStep)`, `MaxCandidates`, `EmptyJSONUnmarshaler[T]()`, `SortedKeys[V]` |
| `filter` | filtrage regex + sélecteur JSON pour la sortie d'outils | `CompileMatcher(pattern)`, `Matcher`, `Selector`, `Compile(pattern)` |
| `marshal` | helpers de marshaling JSON | `MustMarshal(v)`, `Outputs(outputs)` |
| `strutil` | helpers de chaînes | `Truncate`, `StripMarkdownFences`, `ExtractJSONBlock` |
| `redact` | redaction générique et best-effort des secrets, partagée par les composants d'outils : matching de clés, redaction JSON récursive, effacement de littéraux configurés (littéral le plus long d'abord), dérivation de littéraux d'identifiants, nettoyage URL/JDBC/query | `Placeholder`, `IsSensitiveKey`, `JSON`, `Map`, `Literals`, `CredentialLiterals`, `Text` |
| `kretry` | helper de retry pour les erreurs API Kubernetes transitoires | `Retry(ctx, fn)`, `Do(ctx, backoff, fn)`, `IsTransient(err)`, `DefaultBackoff` |
| `fileutil` | helpers de sûreté filesystem (validation de chemins, rejet de symlinks CWE-59/22, détection de binaires, exclusion `.git`) | `ValidateRelativePath`, `ResolveSymlinkSafe`, `IsWithinPath`, `IsBinary`, `RejectDotGitPath`, `ValidateRootDir`, `CopyDir`, `WalkDirFiles`, `SanitizePathSegment`, `SessionDirName`, `SweepStaleDirs` |
| `egress` | proxy egress HTTP/HTTPS par politique — « réseau local interdit par défaut » (blocs RFC1918, ULA IPv6, link-local, loopback, CGNAT, non spécifié et cloud-metadata) avec allowlist ; pour les conteneurs Dagger — plus la sémantique partagée d'IP bloquées, réutilisée par tout contrôle SSRF | `Policy{AllowHosts, AllowCIDRs, AllowLocalNetwork, DefaultDeny}`, `Policy.Allows(host, ip)`, `Policy.ProxyEnv(proxyURL)`, `NewProxy(ctx, pol)`, `Proxy.Serve(ctx, ln)`, `Proxy.Addr`, `Proxy.EnvVars`, `BlockedIPRanges`, `IsBlockedIP(ip)`, `ResolveAndValidateHost(ctx, resolver, host)`, `ResolveAndValidateHostFunc(ctx, lookup, host)`, `LookupIPFunc` |
| `osclient` | constructeur partagé du client OpenSearch v4 entre indexer/retriever/loader/memory | `Config{URLs, Username, Password, TLSSkipVerify}`, `New(ctx, cfg, timeout)` |
| `dagger` | wrapper du client moteur Dagger (conteneurs OCI, volumes de cache partagés, bindings de proxy egress, montage/export de workspace) | `EngineConfig{RegistryAuth, LogOutput, Workdir}`, `NewClient(ctx, cfg)`, `Client.Container(ctx, baseImage, opts...)`, `WithWorkspace/WithWorkdir/WithCacheVolume/WithProfileCaches/WithEgressPolicy/WithUser/WithRegistryAuth`, `Client.EgressProxyService(ctx, pol)`, `ErrEgressProxyUnavailable`, `Client.ExportWorkspace(ctx, container, hostPath)`, `CacheKeyForProfile/Tool`, `CacheMountsForProfile` |
| `workspace` | espace de travail de session : layout pour les clones GitHub et les sandboxes shell (volume partagé Kubernetes ou montage Dagger), plus un `Store` d'artefacts sécurisé implémentant `adk/filesystem.Backend` et `contentcomp.Store`, et la fabrique du middleware d'offload | `Layout{Root, SessionKey, RequireSession, FallbackSessionSegment}`, `NewLayout`, `SessionDir`, `EnsureSessionDir`, `RepoDir`, `Touch`, `StartGC`, `Exists`, `ResolvePath` ; `Config`, `DefaultConfig`, `NewStore`, `Store.ReadFile/WriteFile/Edit/List/Glob/Search/Put/Get/DeleteSessionFor/StartGC/Close`, `ErrSessionRequired/ErrInvalidPath/ErrNotFound/ErrFileTooLarge/ErrQuotaExceeded/ErrBinaryContent/ErrResultTooLarge/ErrClosed`, `NewOffloadMiddleware`, `OffloadConfig`, `CheckStore` |
| `profile` | détection de type de projet + sélection d'image de base pour les sandboxes shell Dagger (fichiers marqueurs : go.mod, package.json, pyproject.toml, pom.xml, Cargo.toml, composer.json, …) ; utilisé uniquement avec un `BackendDagger` explicite, le sidecar Kubernetes exécutant une image de plateforme fixe | `Profile{Name, BaseImage, SystemPrompt, InstallCmd, ToolPresets, Env}`, `Resolver{ImageMap}`, `NewResolver(opts...)`, `Resolver.Resolve(ctx, workdir)`, `DefaultImageMap`, `WithImageOverrides` |

### 10.1 Backends du shell : sidecar Kubernetes (défaut) et Dagger (opt-in)

`components/tool/shell` exécute des commandes sous forme d'argv dans un backend
isolé. Le nom d'outil (`shell_exec`), les paramètres, la primitive de composition
`RawExec` et le contrat de sortie sont identiques pour les deux backends.

- `Config.Backend == ""` passe par `ResolveBackend` vers `DefaultBackend`, qui
  vaut `BackendKubernetes`. Dagger n'est atteignable **que** via un
  `shell.BackendDagger` explicite.
- Il n'y a **aucun repli dans un sens ni dans l'autre**. Une cible manquante, une
  configuration in-cluster absente ou un préflight de Pod en échec renvoie une
  erreur actionnable qui nomme l'élément Kubernetes manquant et l'alternative
  Dagger explicite ; l'autre backend n'est jamais construit.
- Les réglages propres à Dagger (`BaseImage`, `Profiles`, `NetworkPolicy`,
  `CacheKey`, `RegistryAuth`, `SessionIdleTTL`) et les options d'appel propres à
  Dagger (`profile`, `persistChanges`, `allowLocalNetwork`) sont refusés avec
  `ErrUnsupportedBackendOption` sur Kubernetes, y compris via le défaut
  « backend vide ».
- Sur Kubernetes, `Config.Workdir` (ou `Workspace.Root`) est le point de montage
  du volume partagé et vaut `/workspace` par défaut ; le namespace, le Pod et les
  noms de conteneurs viennent de `POD_NAMESPACE`, `POD_NAME`/`HOSTNAME`,
  `SHELL_CONTAINER_NAME` et `AGENT_CONTAINER_NAME` sauf configuration explicite.

**Transport.** `pods/exec` vers un conteneur configuré par l'administrateur dans
un Pod configuré par l'administrateur : un exécuteur WebSocket d'abord, un
exécuteur SPDY en repli limité aux échecs de négociation d'upgrade/proxy, un
exécuteur par appel, et aucune reprise automatique d'une commande.
`MaxConcurrentExecs` (4 par défaut) borne la concurrence par outil ; stdout et
stderr sont drainés dans des buffers bornés (`MaxCaptureBytes`, 1 Mio par défaut)
qui continuent de lire au-delà de la limite et enregistrent les totaux réels. Un
statut de sortie non nul est une donnée : l'`utilexec.ExitError` de client-go
devient `execResult.ExitCode` sans erreur Go, et toute autre erreur de flux
renvoie le code de sortie `-1` avec une erreur enveloppée. Le répertoire de
travail vient d'un préfixe `/usr/bin/env --chdir=<workspace> --` (pas de
`sh -c`, pas de `cd`, pas d'interpolation) après confinement du chemin sous
la racine du workspace et rejet des composants symlink. Le modèle ne choisit
jamais un namespace, un Pod, un conteneur, une image ou une identité.

```mermaid
flowchart LR
    M[LLM] -->|shell_exec argv| T[components/tool/shell]
    T -->|blocklist, workspace et validation des options| K[API Kubernetes]
    K -->|pods/exec WebSocket ou SPDY| S[Conteneur sidecar shell]
    A[Conteneur agent] <-->|même chemin absolu /workspace| V[(emptyDir ou PVC)]
    S <-->|fichiers live| V
    T -.opt-in Dagger explicite.-> D[Snapshots du moteur Dagger]
    S -.aucun env, rootfs ni token de l'agent.-> X[Secrets de l'agent]
    A --- N[Namespace réseau du Pod<br/>partagé avec le sidecar]
    S --- N
```

**Classification et porte (les deux backends).** `Invoke` et `InvokeAsStream`
exécutent, dans l'ordre : `validate.Struct` → `safety.CheckBlocklist` →
`enforceCommandGate` → dry-run → dispatch vers le backend. Le classificateur
(§4.5) est indépendant du backend — il n'inspecte que l'argv — donc une commande
en lecture seule s'exécute sans porte sur Kubernetes comme sur Dagger, tandis
qu'une commande gated passe par dry-run + `confirmed` + `ExecutionAuthorizer`,
indexée sur le nom d'outil `shell_exec` et liée au JSON complet des paramètres
(l'argv exact). Un appel gated non autorisé n'atteint donc jamais l'API
Kubernetes ni le moteur Dagger. L'aperçu dry-run indique
`"class": "safe" | "gated"` et, pour une commande gated,
`"confirmationRequired": true, "confirmed": <bool>` : le modèle apprend ce qu'il
doit demander sans jamais voir de shell.

**`RawExec` est une primitive de confiance, jamais un outil.** `RawExec` exécute
un argv dans le backend et renvoie des octets bruts à un pipeline interne de
confiance (l'outil pipe, le compositeur de l'agent). Il n'applique **aucune**
classification, **aucune** porte et **aucune** redaction : chaque appelant doit
appliquer `GateExecution` lui-même dès que l'argv vient du modèle.
`components/tool/pipe` est un tel appelant (§4.5).

**Isolation du sidecar (SEC-008).** `checkShellIsolation` (appelé par `Check` et
par le préflight du Pod) refuse tout moyen pour le conteneur shell de *lire* les
identifiants de l'agent : chaque `env.valueFrom.secretKeyRef` et
`env.valueFrom.configMapKeyRef`, chaque `envFrom.secretRef` /
`envFrom.configMapRef`, et tout `env` inline dont le **nom** ressemble à un
identifiant (`redact.IsSensitiveKey`, p. ex. `GH_TOKEN`,
`AWS_SECRET_ACCESS_KEY`) sont rejetés avec `ErrSidecarSecurity`. Les volumes
Secret, `hostPath`, `projected` (Secret / token de service account) et tout
volume autre que le workspace partagé et un `emptyDir` privé sont également
refusés. Le sidecar ne peut donc pas exfiltrer un token que le conteneur agent
détient légitimement — et c'est *grâce à* cet invariant que `printenv`/`env`
sont sûrs à classer en lecture seule (§4.5).

**Contrat de stockage.** Le même volume nommé doit être monté en lecture-écriture
au **même chemin absolu et avec le même `subPath` effectif** dans les conteneurs
agent et shell (normalement `/workspace` dans les deux). Les modes d'accès
contraignent des nœuds et des Pods, jamais des conteneurs : `ReadWriteOnce` et
`ReadWriteOncePod` fonctionnent donc pour un agent + sidecar dans un même Pod ;
`ReadWriteMany` est inutile pour cette topologie et ne sert que lorsque plusieurs
Pods sur des nœuds différents écrivent simultanément.

| Type de volume | Agent + sidecar dans un Pod | Exige | Survit au redémarrage du conteneur | Survit à la suppression du Pod |
|---|---|---|---|---|
| `emptyDir` | oui | même volume nommé, même chemin absolu, propriété inscriptible (`fsGroup`), `sizeLimit` optionnelle | oui | non |
| `emptyDir{medium: Memory}` | oui | idem `emptyDir` plus une limite de taille stricte ; les écritures tmpfs comptent dans la mémoire de l'écrivain | oui | non |
| PVC `ReadWriteOncePod` | oui | Kubernetes 1.29+ et un driver CSI supportant RWOP | oui | oui, si le PV/PVC est conservé |
| PVC `ReadWriteOnce` | oui | un provisionneur RWO ; tous les conteneurs du Pod monté le partagent | oui | oui, si conservé et réattachable |
| PVC `ReadWriteMany` | oui, mais inutile | provisionneur multi-nœuds | oui | oui |
| `hostPath` | **interdit** | — | — | — |

Les modes d'accès contrôlent l'attachement, pas la protection en écriture une fois
monté. Un sidecar non-root durci avec un rootfs en lecture seule ne peut pas
écrire un volume `root:root 0755` : le Pod doit définir un
`securityContext.fsGroup` non nul (`fsGroupChangePolicy: OnRootMismatch` évite un
chown récursif à chaque montage ; la politique ne s'applique qu'aux types de
volumes dont la propriété est contrôlée par `fsGroup`, et les drivers CSI gérant
`VOLUME_MOUNT_GROUP` peuvent le faire eux-mêmes). Un volume possédé par root ou
non inscriptible est une erreur de déploiement, pas un bug de la librairie :
`shell.Check` exécute `/usr/bin/test -w <workspace>` et renvoie
`ErrWorkspaceNotWritable` avec le chemin, le statut de sortie et le remède
`fsGroup`/propriété, sans fuiter stderr ni valeur de secret.

Le rootfs de l'image de l'agent et son `/tmp` privé ne sont **pas** le volume
partagé et ne peuvent jamais apparaître dans le shell. Les artefacts partagés vont
dans le montage ; un espace de travail réservé à l'agent exige un `emptyDir`
distinct monté uniquement dans l'agent, et le `/tmp` du sidecar est un `emptyDir`
distinct réservé au sidecar. Les écritures de l'agent, du sidecar et des exec
concurrents sont des opérations POSIX non synchronisées : aucun verrou, aucune
transaction, aucune résolution de conflit. Les workflows ordonnés sont sérialisés
par l'appelant (`pipe` sérialise déjà ses étapes).

**Contrat de sécurité.** Chaque exec exécute `validateSidecarPod`, qui échoue
fermé avec `ErrSidecarNotReady`/`ErrSidecarSecurity` : le Pod est en cours
d'exécution et pas en suppression, le conteneur shell est prêt,
`shareProcessNamespace`, `hostPID`, `hostIPC` et `hostNetwork` sont tous faux (un
namespace PID hôte ou partagé expose `/proc/<pid>/root` et `/proc/<pid>/environ`,
donc l'environnement, les identifiants et le token de l'agent ; les namespaces
hôte IPC et réseau contournent le contrat du sidecar et les contrôles d'egress du
Pod), `automountServiceAccountToken` est explicitement faux, le conteneur shell
est non-root sans escalade de privilèges, avec rootfs en lecture seule, capacités
`ALL` retirées, aucune capacité ajoutée, un profil seccomp, aucun `Secret` en
env/envFrom/volume (y compris un Secret projeté dans un volume `projected`), aucun
`hostPath`, le Pod a un `fsGroup` non nul, et les deux conteneurs montent le
volume attendu au chemin attendu. L'injection d'environnement est refusée sur
tous les canaux (SEC-008) : `valueFrom.secretKeyRef`,
`valueFrom.configMapKeyRef`, `envFrom.secretRef`, `envFrom.configMapRef`, et les
`env` inline dont le **nom** ressemble à un identifiant (`redact.IsSensitiveKey`)
— un opérateur ne peut plus fournir un token au shell via un ConfigMap ou une
valeur littérale, ce qui est précisément ce qui rend `printenv`/`env` sûrs à
classer en lecture seule (§4.5).

Deux règles de montage rendent la garantie sur le token structurelle :

- Le **shell ne monte que des volumes `emptyDir`/PVC** : le workspace partagé et
  un répertoire de travail privé (normalement `/tmp`). Toute autre source
  (`Secret`, `ConfigMap`, tout volume `projected` y compris un Secret ou le token
  de service-account, `CSI`, `DownwardAPI`, `hostPath`, NFS, `ephemeral`,
  `image`) est refusée.
- **Aucun conteneur (agent, init ou sidecar) ne monte un volume non
  `emptyDir`/PVC au niveau ou sous la racine du workspace partagé.** Le shell lit
  toute cette arborescence : un volume d'identifiants monté là par n'importe quel
  conteneur serait lisible par des commandes pilotées par le modèle. Le token
  projeté de l'agent sur `/var/run/secrets/kubernetes.io/serviceaccount` est hors
  du workspace et reste valide.

Le processus shell ne reçoit donc aucun token Kubernetes : une commande pilotée
par le modèle ne peut pas utiliser l'identité du Pod pour modifier le Deployment
courant avec `kubectl`, lire un Secret ou s'élever dans le cluster. Le Role
namespacé de l'agent n'accorde que `get` sur `pods` et `create` sur `pods/exec`
avec des `resourceNames` limités à son propre Pod. Il s'agit d'un contrat sur la
spécification du Pod, pas d'un bac à sable d'identité : les identifiants ambiants
du cloud ou du nœud (rôles d'instance, endpoints de métadonnées, drivers CSI de
secrets accessibles depuis le shell) restent à la charge de la plateforme et
exigent des contrôles d'egress et d'identité hors de cette librairie.

#### Intégration Helm

`eino-ext` ne fournit **aucun** chart Helm, chart de librairie ni helper
`include` : le manifeste ci-dessous est un extrait documenté à copier dans le
chart du client. L'image réutilisable du sidecar et tout chart de librairie Helm
appartiennent à
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).
Le StatefulSet et le RBAC complets, copiables tels quels, se trouvent dans
[`components/tool/shell/README.md`](../../components/tool/shell/README.md#helm-integration-snippet).

Le préflight valide le Pod, pas seulement le conteneur : les champs obligatoires
au niveau du Pod sont donc :

- `automountServiceAccountToken: false`, avec le token/CA projeté monté
  uniquement dans le conteneur agent sur
  `/var/run/secrets/kubernetes.io/serviceaccount` (hors du workspace) ;
- aucun `shareProcessNamespace`, `hostPID`, `hostIPC` ni `hostNetwork` ;
- un `securityContext.fsGroup` non nul partagé par les deux conteneurs ;
- les deux conteneurs montant le même `emptyDir` ou PVC sur `/workspace`, avec le
  même `subPath` vide, en lecture-écriture et sans propagation de montage ;
- le shell ne montant que le workspace et un `emptyDir` privé sur `/tmp` ;
- un Role limité à `get` sur `pods` et `create` sur `pods/exec` avec
  `resourceNames: [<nom-de-pod-stable>]` — un nom de pod de StatefulSet
  (`agent-0`), car les noms aléatoires d'un Deployment obligeraient à élargir le
  Role ;
- `POD_NAMESPACE` et `POD_NAME` injectés dans le conteneur agent, pour que
  `shell.Config{}` résolve sa cible depuis l'environnement et que `Workdir` vaille
  `/workspace` par défaut.

**Limites de location.** Un sidecar dans le même Pod isole l'environnement et le
système de fichiers de l'agent, pas le namespace réseau, l'identité du Pod, les
services en loopback ni les autres répertoires d'un volume partagé. Un Pod est un
domaine de confiance shell : utiliser des Pods et volumes séparés pour des
locataires mutuellement hostiles, ne pas exposer d'API agent privilégiée non
authentifiée sur le loopback du Pod, et se rappeler qu'un `NetworkPolicy`
ordinaire voit le Pod et non le conteneur : des besoins d'egress différents entre
agent et shell exigent des Pods séparés (ou Dagger explicite). Les répertoires de
session du workspace sont des identifiants, pas des frontières d'autorisation.

**Sortie.** `Invoke` et le rejeu de stream partagent un seul formateur : stdout
filtré, un cadre `[stderr]` explicite, `[exit code: N]` après les diagnostics, et
des marqueurs qui nomment les limites, les totaux et le conseil d'affinage. Les
défauts Kubernetes sont 64 Kio et 500 lignes par flux (`MaxOutputBytes`,
`MaxOutputLines`) ; Dagger conserve une présentation illimitée sauf configuration,
et aucun des deux ne tronque silencieusement. L'UTF-8 invalide et les octets NUL
sont remplacés et signalés. Le texte `Invoke`/stream Kubernetes passe par
`redact.Text`, tandis que `RawExec` ne masque jamais et renvoie `ErrOutputLimit`
avec les octets capturés lorsqu'un flux dépasse `MaxCaptureBytes`, au lieu de
livrer un résultat partiel à un pipeline de confiance.

**Chemin Dagger (opt-in explicite).** La détection de profil choisit une image
OCI, un snapshot de conteneur est mis en cache par
`{session, profile, baseImage, owner, repo}` avec les volumes de cache apt, le
service de proxy egress est lié quand `NetworkPolicy` est défini, et `/workspace`
est remonté à chaque exec. Les écritures sont jetables sauf si un appel de clone
GitHub pose `persistChanges: true`, qui exporte `/workspace` et synchronise les
entrées hors `.git` (refusé en mode session partagée générale). `SessionIdleTTL`
(1 h par défaut) évince les snapshots inactifs. `profilesupervisor` épingle
`BackendDagger` à la fois dans sa construction par profil et dans son check de
santé : il continue donc de sélectionner des images par profil quel que soit le
défaut du shell.

**Stratégie de test.** La couverture Kubernetes utilise un clientset factice et un
`remotecommand.Executor` factice : readiness, RBAC, chaque violation de
durcissement/montage/`fsGroup`, wrapping du cwd, codes de sortie, erreurs de
transport sans reprise, capture bornée, concurrence, résultats de `test -w` et
requête d'URL `pods/exec` sont déterministes et n'exigent ni cluster ni Dagger.
Les tests opt-in (`EINO_K8S_SHELL_E2E`, `EINO_DAGGER_E2E`) journalisent le premier
appel et le p50 à chaud pour la même séquence d'echo plus le comportement en
sortie volumineuse ; ils n'imposent aucun seuil de temps et aucune affirmation de
latence ou de qualité de réponse n'est faite sans ces chiffres.

### 10.2 Flux de données du workspace (store, shell, offload, contextopt)

Le système de fichiers hôte est l'unique source de vérité. Deux dispositions
coexistent :

- le layout historique de clone GitHub `<Root>/<session>/<owner>/<repo>`, monté
  par `shell_exec` quand `owner`/`repo` sont fournis ; les écritures du
  conteneur sont jetables sauf si l'appel active `persistChanges`, qui exporte
  `/workspace` et synchronise les entrées hors `.git` (le `persistChanges` est
  refusé en mode session partagée générale) ;
- le layout du store d'artefacts
  `<BaseDir>/<session-hash>/{plans,logs,outputs,content}`, écrit par les outils
  `file_*`, le middleware d'offload et `contextopt`, et monté sur `/workspace`
  **comme répertoire de session uniquement** par `shell_exec` sans
  `owner`/`repo`.

Seuls des chemins relatifs à la session traversent la frontière outil/LLM : le
même chemin vaut dans `file_read` et comme `/workspace/<chemin>` dans la
sandbox. Avec le backend sidecar Kubernetes, le chemin de la sandbox est le
volume partagé lui-même : une écriture est immédiatement visible pour les outils
`file_*`, et `persistChanges` ne s'applique pas (l'appel est refusé). Le chemin
d'export/synchronisation du diagramme est celui du backend Dagger.

```mermaid
flowchart LR
    subgraph host["Système de fichiers hôte (source de vérité)"]
        ROOT["racine layout<br/>&lt;Root&gt;/&lt;session&gt;/&lt;owner&gt;/&lt;repo&gt;"]
        SDIR["répertoire de session du store<br/>&lt;BaseDir&gt;/&lt;session-hash&gt;/"]
        ROOT --- GIT[".git (refs live)"]
    end

    subgraph tools["outils"]
        CLONE["github_repo_clone"]
        GEDIT["github file_* (clone)"]
        FEDIT["file_read/write/list/glob/search"]
        EXEC["shell_exec<br/>owner + repo"]
        SEXEC["shell_exec<br/>sans owner/repo"]
    end

    subgraph mw["middlewares"]
        OFF["offload (reduction amont)"]
        CTX["Backend contextopt"]
    end

    subgraph dagger["Moteur Dagger"]
        WSR["/workspace = clone"]
        WSS["/workspace = session"]
    end

    CLONE --> ROOT
    GEDIT --> ROOT
    ROOT -->|"Host().Directory"| WSR
    EXEC --> WSR
    FEDIT --> SDIR
    SEXEC -->|"Host().Directory"| WSS
    WSS --- SDIR
    OFF -->|"Store.Write outputs/trunc/..."| SDIR
    CTX -->|"Store.Put content/sha256/..."| SDIR
    WSR -->|"persistChanges=true (clone seul)"| ROOT
    WSR -->|"false (défaut)"| DROP["couche jetable"]
    SDIR -->|"aperçu + chemin relatif"| MODEL["contexte du modèle"]
    MODEL --> FEDIT
    MODEL --> SEXEC
```

Autres `libs/` :

| Package | Rôle |
|---|---|
| `contentcomp` | contrats de compresseurs déterministes (`Store`, `Compressor`, `Ref`, `MemoryStore`) — §6.3 |
| `costtrack` | façade de suivi des coûts — §7.2 |
| `counter` | comptage de tokens — §7.3 |
| `docid` | IDs de documents déterministes et hashes de contenu (xxh3) : `ComputeBaseID(identifier)`, `ComputeContentHash(content)` |
| `modelsdev` | catalogue models.dev + pricer — §7.3 |
| `otelmetrics` | scope de métriques OTel — §7.5 |
| `promptenhance` | réécriture de prompt avec un petit modèle (kilocode « Enhance Prompt ») : `NewEnhancer(ctx, *Config)`, `Enhancer.Enhance/EnhanceInContext` ; échappe les délimiteurs `<context>`/`<draft>` et retire les caractères de contrôle du contenu embarqué |
| `sparkhistory` | client REST autonome en lecture seule du Spark History Server (Resty v2.17.2) : `Config`/`API` exportés, DTO bruts SHS v1, `SparkTimestamp`, `APIError` typée — §3.1 et §14.9 |
| `summarizer` | interface `Summarizer` + `SummarizerFunc` — §6.4 |

### 10.3 Application de la politique d'egress (proxy via tunnel hôte)

`WithEgressPolicy(pol)` lie un proxy fonctionnel et définit les variables
d'environnement du proxy dans le conteneur. Le proxy est le vrai `egress.Proxy`
exécuté dans le **processus client** (le serveur MCP), pas une image de
conteneur et pas un second moteur de politique. `EgressProxyService` le démarre
sur `127.0.0.1:0` et l'expose aux conteneurs via un tunnel hôte Dagger
(`Host().Service` avec port forwarding) sur le port `3128`, lié sous le nom
`eino-egress`.

L'application de la politique se fait donc en Go, sur la même valeur `Policy`
que celle configurée par l'appelant : aucune politique n'est traduite vers un
dialecte ACL étranger, rien n'est compilé dans le moteur, et aucune image de
proxy n'est à publier. Les proxys sont mis en cache par empreinte de politique :
un seul listener et une seule goroutine servent tous les conteneurs qui
partagent une politique équivalente ; `Client.Close()` les arrête tous.

La politique n'est consultée que par le backend Dagger. `Params.AllowLocalNetwork`
est déclaré dans l'API du shell mais n'a aucun consommateur à l'exécution dans ce
dépôt : il ne peut ni élargir ni restreindre l'egress ; sur Kubernetes le
paramètre est refusé avec `ErrUnsupportedBackendOption`, et l'egress est ce que le
`NetworkPolicy` du Pod autorise pour l'ensemble du Pod.

Une politique nulle est un no-op strict : pas de proxy, pas de binding de
service, pas de variable d'environnement. Si une politique est définie mais que
le proxy ne peut pas démarrer, `Container()` renvoie une erreur enveloppant
`ErrEgressProxyUnavailable` au lieu de retourner silencieusement un conteneur
sans restriction.

```mermaid
flowchart LR
    subgraph client["Processus serveur MCP (hôte)"]
        POL["egress.Policy<br/>AllowHosts / AllowCIDRs<br/>AllowLocalNetwork / DefaultDeny"]
        PROXY["egress.Proxy<br/>http.Handler<br/>127.0.0.1:éphémère"]
        CACHE["Client.proxies<br/>indexé par empreinte de politique"]
        POL --> PROXY
        PROXY --> CACHE
    end

    subgraph engine["Moteur Dagger"]
        TUNNEL["Host().Service<br/>PortForward 3128 -> éphémère"]
        subgraph cont["conteneur"]
            ENV["HTTP_PROXY / HTTPS_PROXY<br/>= http://eino-egress:3128<br/>NO_PROXY = eino-egress,localhost"]
            TOOL["curl / go / npm / pip"]
            RAW["nc / psql / kubectl"]
        end
    end

    CACHE --> TUNNEL
    TUNNEL -->|"alias eino-egress"| cont
    TOOL -->|"respecte HTTP_PROXY"| TUNNEL
    TUNNEL --> PROXY
    PROXY -->|"Allows(host, ip) OK<br/>dial sur l'IP épinglée"| NET["destination autorisée"]
    PROXY -.->|"403 refusé"| TOOL
    RAW == "CONTOURNE le proxy<br/>(contrôle souple)" ==> NET
```

Le proxy est un **contrôle souple**. `HTTP_PROXY` est une convention respectée
par les clients HTTP ; les outils TCP bruts (`nc`, `psql`, `kubectl`, `ssh`,
les dialers directs) l'ignorent et atteignent le réseau sans filtrage. Cela a
été vérifié depuis un conteneur soumis à une politique : `nc -z -w 5 github.com
443` a réussi alors que la politique refusait `github.com`. Une garantie forte
exige des règles nftables/iptables côté opérateur ou un `NetworkPolicy`
Kubernetes sur le moteur.

**Sémantique partagée des IP bloquées (fondation de SEC-006).** Le proxy n'est
plus le seul consommateur de la règle « le réseau local est interdit » :

| Symbole | Sémantique |
|---|---|
| `egress.BlockedIPRanges` | les `[]*net.IPNet` canoniques (RFC1918, loopback, link-local dont `169.254.169.254`, ULA/link-local IPv6, CGNAT `100.64/10`, non spécifié et les autres blocs réservés) |
| `egress.IsBlockedIP(ip)` | test d'appartenance à ces plages — l'unique source de vérité pour « cette destination est-elle locale ? » |
| `egress.ResolveAndValidateHost(ctx, resolver, host)` | résout avec le resolver fourni (`nil` ⇒ système) et renvoie `(ips, error)`, en fail-closed dès que **une** réponse est bloquée : une réponse DNS split-horizon ne peut pas faire passer une adresse privée |
| `egress.ResolveAndValidateHostFunc(ctx, lookup, host)` + `LookupIPFunc` | la couture injectable utilisée par les tests et les composants qui possèdent leur resolver |

`IsBlockedIP` est délibérément **plus étroit** que `Policy.Allows` : le proxy
garde son propre `isLocalIP` plus les allowlists (un opérateur peut
légitimement autoriser un hôte privé via `AllowHosts`/`AllowCIDRs`), alors
qu'`IsBlockedIP` est le « ne jamais composer cette adresse » inconditionnel des
clients in-process. `web_fetch` (§3.3) l'utilise deux fois — dans le contrôle
préalable et dans le dialer qui se connecte à l'**IP validée** — si bien qu'un
serveur DNS rebindeur ne peut pas gagner la course entre les deux.

Les presets de cache `dagger` (`CacheMountsForProfile`, `WithProfileCaches`)
retournent des chemins de toolchain et de gestionnaire de paquets hors de
`/workspace`, afin qu'un volume de cache n'occulte jamais une partie de
l'arborescence que `ExportWorkspace` recopie.

---

## 11. Catalogue des middlewares — `components/middleware`

Tous sont des `adk.ChatModelAgentMiddleware` (embarquent
`*adk.BaseChatModelAgentMiddleware`), enregistrés sur
`adk.ChatModelAgentConfig.Handlers` :

| Middleware | Hook(s) | Rôle |
|---|---|---|
| `safety` | `Wrap*ToolCall` ×4 | audit + politique CEL + porte dry-run/confirmed + autorisation hôte (§4.3) |
| `contextopt` | `BeforeModelRewriteState` | réécrit `state.Messages` avec l'historique optimisé (§6.2) |
| `promptenhance` | `BeforeModelRewriteState` | réécrit le dernier message utilisateur via `libs/promptenhance` ; quand `AutoAccept=false`, retourne un `InterruptError` (`InterruptInfo{Original, Enhanced}`) pour que le consommateur présente le prompt amélioré et reprenne avec un `Choice{Action: original\|enhanced\|modified\|skip_always, Text}` (`WithChoice(ctx, choice)`) ; idempotent via un marqueur ; ne mute jamais les messages de l'appelant |
| `agentattr` | `BeforeAgent`, `BeforeModelRewriteState`, `Wrap*ToolCall` ×4 | propage `activity.WithAgentMeta(ctx, {Name, Model, Description})` pour que les événements activity/log/otel soient attribués à l'agent (`Config{AgentName requis, Model, Description}`) |

---

## Serveurs MCP

Les serveurs MCP, le service d'approbation et leur déploiement vivent dans
[`webcenter-fr/go-mcp-platform`](https://github.com/webcenter-fr/go-mcp-platform).

---

## 12. Conventions des composants (checklist)

Chaque nouveau composant/middleware/lib suit :

- Struct `Config` avec tags `validate` + `jsonschema` ; `New...` applique les
  défauts puis appelle `validate.Struct(cfg)`.
- `ctx context.Context` en premier paramètre, propagé partout.
- `emperror.dev/errors` pour l'enveloppement ; sentinelles comparées avec
  `errors.Is`.
- Vérification d'interface à la compilation `var _ Iface = (*T)(nil)`.
- `*_test.go` table-driven (pas de service externe live ; mocks/httptest/envtest).
- `README.md` (rôle, extrait de constructeur, câblage).
- Commentaire de package `// Package xxx ...`.
- `check.go` + `check_test.go` avec `Check(ctx, cfg) checkup.Results` sondant la
  connectivité/les RBAC par instance.
- Prompts dans `prompts/*.md` embarqués avec `//go:embed`.
- Pas d'en-tête de licence. Nommage : `ToJSON`, `URL`, `OpenSearch`, `GitHub`, `ID`.
- Portes : `make test` (pas un `go test` nu), `make lint`,
  `bash scripts/check_components.sh`.

---

## 13. Résumé

| Besoin | Où | Mécanisme |
|---|---|---|
| Sûreté d'approbation / mutation | `libs/toolkit/safety`, `libs/toolkit/confirm`, `components/middleware/safety` | classificateur d'argv (§4.5) pour une porte conditionnelle ; porte dry-run/confirmed + `ExecutionAuthorizer` (côté hôte) + seconde couche par outil ; fail closed ; audité |
| Egress réseau / SSRF | `libs/toolkit/egress`, `components/tool/websearch`, `components/document/loader/github` | sémantique partagée des IP bloquées, dial sur l'IP validée, revalidation des redirections, allowlist d'hôtes et identifiants par hôte |
| Hygiène des identifiants | `libs/toolkit/redact`, `components/tool/grafana`, `components/model/copilot`, `components/tool/shell` (isolation du sidecar) | corps d'erreur redactés avant troncature ; les identifiants n'atteignent jamais le conteneur shell |
| Isolation des tenants | `components/memory` (+ `session`, `file`) | `ValidateIDSegment` avant toute I/O, confinement `os.Root` |
| Historique conversationnel | `components/memory` (+ `session`, `runner`, `file`, `opensearch`) | `Memory`/`Conversation`, fenêtrage (`SelectWindow`), marqueurs, tours de session, pont adk |
| Compaction de contexte | `components/middleware/contextopt`, `libs/contentcomp`, `libs/summarizer` | optimiseur pur (trim/compress/prune/summarize), compresseurs déterministes, summariseur LLM |
| Économies de coûts & observabilité | `callbacks/activity`, `libs/costtrack`, `libs/counter`, `libs/modelsdev`, `callbacks/log`, `callbacks/oteltrace`, `libs/otelmetrics` | bus d'événements typé + SSE/Prometheus/OTel, tarification catalogue, analyse de complexité |
| Mémoire long terme | `components/agent/memory` | retrieve → enrich → extract → store ; maintainer ; mode trace |
| Qualité de prompt | `components/middleware/promptenhance`, `libs/promptenhance` | réécriture par petit modèle + interruption de confirmation humaine |
| Attribution d'agent | `components/middleware/agentattr` | métadonnées agent/modèle dans le contexte des callbacks |
| Workspace | `libs/toolkit/workspace`, `components/tool/github`, `components/tool/shell` | le clone hôte est la source de vérité ; le sidecar Kubernetes partage le volume live, Dagger monte un snapshot à chaque exec ; l'export opt-in Dagger exclut `.git` |

---

## 14. Plongées dans l'implémentation

Les sections précédentes décrivent les concepts et l'API publique. Cette
section explique **comment l'implémentation fonctionne réellement** — les
chemins de code internes et les algorithmes — pour qu'un développeur puisse lire,
modifier et déboguer les bibliothèques.

### 14.1 Dans la porte de sûreté : le chemin de code preflight
(`components/middleware/safety/middleware.go` ; le handler MCP dans `webcenter-fr/go-mcp-platform` partage la même logique)

Par appel d'outil :

1. **Parser les args** → `map[string]any` (pour la politique) ; la chaîne JSON
   brute est gardée pour la porte.
2. **Politique** (`safety.Policy.Evaluate`) : expressions CEL sur `params` +
   `toolName`. Le premier échec rejette et audite `PhaseRejected` avec
   `PolicyPass=false`.
3. **Porte** (outils d'écriture uniquement) : `safety.ExtractGateParams(args)`
   désérialise `{dryRun, confirmed}`. Puis `safety.ShouldGateWithAuthorization` :
   - pas un outil d'écriture → autorisé ;
   - `dryRun` → autorisé (phase `dry-run`) ;
   - pas `confirmed` → `ErrGateRequired` ;
   - `confirmed` + pas d'authorizer → `ErrExecutionNotAuthorized` (fail closed) ;
   - `confirmed` + l'authorizer refuse → refus ;
   - `confirmed` + l'authorizer autorise → autorisé, et le ctx est marqué
     `safety.WithExecutionAuthorized(ctx, toolName)` (phase `execute`).
4. **Exécution** : `tool.InvokableRun(execCtx, args)`. Le
   `confirm.RequireConfirmationCtx` de l'outil revérifie
   `safety.ExecutionAuthorizedFor(ctx, toolName)` — une **seconde couche** qui
   protège aussi l'invocation directe (hors middleware).
5. **Audit** : un `safety.AuditEvent` (phase, args, résultat/erreur,
   `PolicyPass`, métadonnées d'identité) est écrit dans l'`AuditSink`
   (best-effort).

Comme `shell_exec` et `pipe_exec` ne sont plus déclarés comme write tools (§4.5),
l'étape 3 les ignore ; ils appliquent eux-mêmes le même helper `GateExecution`,
juste après leur contrôle de blocklist et avant le premier effet de bord. Le
middleware reste la couche audit + politique pour chaque appel, et le grant de
ctx qu'il produit est consommé à l'identique par la porte côté outil.

Le mécanisme du grant ctx : `WithExecutionAuthorized` stocke
`map[string]struct{}{toolName}` sous une clé de ctx non exportée ;
`ExecutionAuthorizedFor` la lit (fail-closed si ctx nil / nom vide). Le modèle ne
peut pas écrire dans le ctx, donc l'injection de prompt ne peut pas fabriquer un
grant.

### 14.2 Dans `SelectWindow` : le fenêtrage par recherche binaire
(`components/memory/conversation.go`)

`SelectWindow(msgs, count, budget, maxWindowTokens)` retourne
`[dernier résumé + messages suivants]` dans un budget de tokens :

1. `budget <= 0` → utiliser `maxWindowTokens` ; toujours `<= 0` → pas de
   plafond.
2. `startIdx` = index du dernier message résumé (`LastSummaryIndex`), sinon 0.
   `window = msgs[startIdx:]`.
3. Si `count(window) <= budget` → retourner tel quel (fast path).
4. Si `n == 1` → retourner (rien à élaguer).
5. **Sans résumé** : recherche binaire du `trimStart` le plus à gauche tel que
   `count(window[trimStart:]) <= budget`, en gardant toujours le dernier message.
   Si même le dernier message dépasse le budget, ne retourner que lui.
6. **Avec un résumé** : préserver `window[0]` (le résumé) et le dernier message ;
   recherche binaire de `trimStart` dans `[1, n-1]` ; si même `[résumé, dernier]`
   dépasse le budget, retourner cette fenêtre minimale.

La recherche binaire rend l'élagage en O(log N) appels de comptage de tokens au
lieu de O(N).

### 14.3 Dans le pont runner : proxy + persist
(`components/memory/runner/runner.go`)

`runner.Run(cfg)` duplique le flux d'événements adk une fois (`schema.Pipe` +
`Copy(2)`) et lance deux goroutines :

- **proxy** (streame vers le client) : lit `cfg.Iterator`
  (`adk.AsyncIterator[*adk.AgentEvent]`) ; pour chaque événement correspondant au
  `Predicate` (défaut : `Role(Assistant)`), le transmet au `StreamReader`
  retourné — token par token pour les événements streamés (`proxyStream`),
  entier pour les non-streamés. Les erreurs positionnent le drapeau
  `incomplete` et sont transmises ; `OnError` peut construire une notice
  éphémère.
- **persist** (écrit l'historique) : draine la seconde copie ; saute les messages
  nil/éphémères/appel-d'outil ; `schema.ConcatMessages` réassemble la réponse ;
  si aucun contenu assistant → `turn.Discard()` (pas d'utilisateur orphelin) ;
  si `incomplete` → `memory.MarkIncomplete` ; puis `turn.CommitAssistant(msg)`.

Le run est piloté sous `context.Background()` pour qu'une déconnexion client
n'aborte ni la génération ni la persistance.

### 14.4 Dans `Optimize` : le pipeline de compaction
(`components/middleware/contextopt/optimizer.go`)

`Optimize(ctx, msgs)` (du moins cher au plus cher), sans jamais muter l'entrée
(clone seulement les messages modifiés) :

1. `trimBeforeLastSummary` — abandonner tout ce qui précède le dernier message
   `IsSummary`.
2. `runVolatileCheck` — scan warn-only des tokens volatils (ISO-8601, UUIDs,
   `*_id`) dans le préfixe en cache ; les trouvailles vont à
   `VolatileObserver`.
3. `applyContentCompressors` — exécuter chaque `contentcomp.Compressor` sur les
   sorties d'outils (sauter pruned/compressed/vide) ; marquer les résultats avec
   `CompressedMarkerKey` (idempotent).
4. `pruneToolOutputs` (si activé) — parcourir à rebours depuis la fin ; compter
   les tours utilisateur ; protéger les `max(TailTurns, 2)` tours les plus
   récents ; s'arrêter à un résumé ou un message déjà élagué ; sauter
   `ProtectedTools` ; accumuler les estimations de tokens jusqu'à dépasser
   `PruneProtectTokens`, puis marquer ces messages d'outils. Si le total élagué
   `<= PruneMinimum`, ne rien faire. Avec `Backend` défini, le contenu original
   est offloadé (`Backend.Put` → `Ref`) et le message garde `PruneRefKey`
   (réversible via `RestorePruned`) ; sinon le contenu est tronqué à
   `ToolOutputMaxChars`. Les messages élagués sont marqués `PruneMarkerKey`.
5. Au dépassement (`IsOverflow`) avec un `Summarizer` : `selectTail` scinde en
   une tête résumable et un tail verbatim (par `TailTurns` /
   `PreserveRecentTokens`, avec `splitTurn` pour un tail partiel) ; la tête est
   résumée (`Summarizer.Summarize(head, previousSummary)`) en un
   `memory.NewSummaryMessage` ancré ; résultat = `[résumé] + tail`.
6. `applyVerbositySteer` — ajouter `VerbositySteer` à la fin du premier message
   système (append-only, cache-safe).

### 14.5 Dans `jsoncrush` : le remontage de `_defaults`
(`libs/contentcomp/jsoncrush`)

Pour un tableau JSON d'objets, `Crush` produit un tableau équivalent plus petit :

1. Parser l'entrée ; vérifier que c'est un tableau d'objets.
2. Calculer les clés présentes dans **chaque** ligne (intersection), dans l'ordre
   trié.
3. Émettre `_defaults` : un objet avec ces clés communes et leurs valeurs
   (identiques).
4. Émettre par ligne des objets ne contenant que les clés dont la valeur
   **diffère** de `_defaults` (déviations).
5. Retourner la forme écrasée seulement si elle est réellement plus petite ;
   sinon retourner l'entrée inchangée (`changed=false`).
6. Idempotent : `IsCrushed` détecte un tableau déjà écrasé (`_defaults` présent),
   donc `Compress(Compress(x)) == Compress(x)`.

Avec `WithStore`, les colonnes haute entropie quasi uniques sont offloadées
derrière des handles `contentcomp.Ref` (avec perte mais réversible). `Expand` /
`ExpandWithStore` inversent la transformation.

### 14.6 Dans le `Handler` d'activity : callback → événement
(`callbacks/activity/handler.go`)

Le handler implémente `callbacks.Handler` et traduit le cycle de vie des
composants en `activity.Event` sur le `Bus` :

- **Modèle `OnStart`** → `step.started` + `text.started` ; stocke les messages
  d'entrée dans le ctx (pour le fallback du compteur de tokens).
- **Modèle `OnEndWithStreamOutput`** → un goroutine draine le stream de sortie
  copié : accumule le texte (`text.delta` … `text.ended`), le raisonnement
  (`reasoning.started/delta/ended` avec un `ReasoningID`), l'usage et le finish
  reason ; à l'EOF émet `step.ended` (`StepEnded{Finish, Cost, Tokens,
  Estimated}`) ; en cas d'erreur émet `step.failed`. Le coût vient du `Pricer` ;
  quand l'usage est nil et qu'un `TokenCounter` est défini, les tokens sont
  estimés (`Estimated: true`).
- **Outil `OnStart` / `OnStartWithStreamInput`** → `tool.input.started`,
  `tool.input.delta`…, `tool.input.ended`, `tool.called` (un `CallID` est généré
  et stocké dans le ctx pour la corrélation).
- **Outil `OnEnd` / erreur** → `tool.success` / `tool.failed`.
- `Needed` (TimingChecker) saute les timings de stream quand le bus n'a pas
  d'abonnés pour la session (`SubscriberCounter`).

L'attribution session/agent est lue depuis le ctx (`activity.WithSession`,
`activity.WithAgentMeta` — définis par `middleware/agentattr`) ; un seul
`agent.switched` est émis par transition.

### 14.7 Dans le pricer : la formule de coût (`libs/modelsdev/pricer.go`)

`CatalogPricer.Cost(gatewayModel, tokens)` :

1. `Resolve(gatewayModel)` → `(provider, id)` ; inconnu → `ok=false` (ne devine
   jamais).
2. `Catalog.Model(provider, id)` →
   `Model{Cost *Cost{Input, Output, CacheRead, CacheWrite}}` (USD par million de
   tokens) ; coût nil → 0.
3. `Cost = Σ (tokens.type / 1e6) × cost.type` sur `input`, `output`, `cache_read`,
   `cache_write`. Les tokens de raisonnement sont un sous-ensemble de la sortie
   (jamais tarifiés séparément).
4. `Savings = (cacheRead / 1e6) × max(0, cost.Input − cost.CacheRead)`
   (informatif ; non soustrait du total).

### 14.8 Dans l'agent mémoire : extracteur + maintainer
(`components/agent/memory`)

- **Extracteur** : construit un prompt depuis un template embarqué
  (`prompts/*.md`) avec le contenu utilisateur + le contenu assistant (ou une
  trace de run rendue en mode trace), appelle le modèle, extrait le premier bloc
  JSON équilibré (`strutil.ExtractJSONBlock`), désérialise
  `[]ExtractionResult`, et garde les résultats avec `Confidence >= 0.7`. Les
  résultats sont stockés comme `Entry` → `schema.Document` avec des IDs
  déterministes.
- **deterministicMemoryID** =
  `sha256(category + "\x00" + normalizedContent)[:32]` — réapprendre une mémoire
  identique écrase (même ID) au lieu de dupliquer.
- **Maintainer** (arrière-plan, `MaintenanceInterval`) : `groupBySimilarity`
  groupe les docs par catégorie, puis `clusterByTextOverlap` clusterise au sein
  d'une catégorie par similarité de Jaccard `textSimilarity` (seuil 0.8).
  `mergeGroup` demande au LLM de dédupliquer (template embarqué
  `dedup_system.md`), avec repli sur un join `« ; »` ; le doc fusionné est stocké
  et les originaux supprimés (métadonnée `merged_from`).
- **Récupération** : `buildQuery` joint les ≤2 derniers messages utilisateur
  (tronqués à `MaxQueryChars`) ; `store.Retrieve` (BM25/kNN) retourne les docs,
  filtrés par `user_id` quand scopé, plafonnés à `MaxMemoriesPerRetrieve` ; les
  mémoires sont injectées comme message système marqué
  (`NewMemoryContextMessage`) avant le premier message système (ou prépendues).

### 14.9 Dans `libs/sparkhistory` : lectures REST bornées et alignement des quantiles

`Client.getJSON` est l'unique point d'entrée transport : il dérive un
`context.WithTimeout` par requête, applique les paramètres de chemin validés et
les paramètres de requête `url.Values`, puis appelle `Get` de Resty. Resty
bufferise et ferme le corps avec la limite non compressée appliquée ; en cas de
succès, `getJSON` décode lui-même `Response.Body()` avec `goccy/go-json`, donc
un corps vide, HTML ou malformé devient `ErrorKindDecode` au lieu d'un succès à
valeur zéro.

```mermaid
flowchart LR
    REQ["getJSON(operation, template,<br/>pathParams, query)"] --> CTX["context.WithTimeout"]
    CTX --> GET["GET Resty (parsing bufferisé normal)"]
    GET -->|ErrResponseBodyTooLarge| BIG["ErrorKindResponseTooLarge"]
    GET -->|ErrAutoRedirectDisabled| RED["ErrorKindRedirect"]
    GET -->|transport / annulation| TRANS["ErrorKindTransport (cause préservée)"]
    GET -->|2xx| DEC["json.Unmarshal(Response.Body())"]
    GET -->|4xx/5xx| HTTP["ErrorKindHTTP + corps nettoyé à 512 runes"]
    DEC -->|invalide| DECERR["ErrorKindDecode (aucun payload réémis)"]
    DEC -->|valide| OUT["DTO brut"]
```

Le composant ne voit jamais un payload décodé sans bornes : `MaxResponseBytes`
est le garde-fou mémoire dur, `MaxSQLNodes` / `MaxPlanCharacters` /
`MaxTextCharacters` bornent la présentation, et `MaxPlanCharacters` s'applique
indépendamment au plan complet et à chaque vue AQE. `splitAQEPlanViews` scanne
les lignes brutes à la recherche de `== Initial Plan ==` / `== Final Plan ==`
(éventuellement préfixés `+`/`-` par un diff), joint les sections répétées d'un
même type dans l'ordre de rencontre et laisse une vue absente à nil au lieu de
substituer le plan complet.

`quantilesFromDistribution` aligne le tableau `quantiles` de SHS avec chaque
tableau de métrique par index. Une métrique absente reste nil sans
avertissement ; une métrique présente dont le tableau est plus court conserve
ses valeurs alignées et ajoute un avertissement nommant la métrique.
`positiveRatio` renvoie nil sauf si les deux opérandes existent et si le
dénominateur est strictement positif, ce qui garde le JSON exempt de
`NaN`/`Inf` et évite qu'un dénominateur nul se lise comme « pas de skew ».

### 14.10 Dans `workspace.Store` : confinement, atomicité, pagination, GC

`Store` est le seul écrivain d'un répertoire de session, ce qui lui permet de
garantir un petit ensemble explicite de propriétés.

**Résolution de session et verrous.** `resolveSession` lit la valeur de session
ADK (`session_id` par défaut) et la transforme via `Layout.SessionSegmentFor` :
un id non vide devient les 16 premiers caractères hexadécimaux de son SHA-256, un
id vide devient `FallbackSessionSegment` et échoue en mode fermé quand
`RequireSession` est actif. Le segment est validé comme un unique composant de
chemin avant toute jointure. Les verrous vivent dans une map ref-comptée de
`sync.RWMutex` (calquée sur `memory/session`) : les lectures et recherches
prennent `RLock`, les écritures/édition/suppression/GC prennent `Lock`, et une
entrée disparaît quand la dernière référence est relâchée — la map ne peut pas
croître. Le verrou de map n'est jamais tenu pendant une I/O fichiers.

**Confinement.** Les chemins d'outil sont d'abord normalisés
(`normalizeRelPath`) : chemins absolus Unix/Windows/UNC, antislashs, octets NUL,
segments `..`, `.git` et `.workspace` sont rejetés. Chaque composant est ensuite
`Lstat`é et tout symlink est refusé. La lecture/écriture/renommage réelle **et
chaque parcours d'arbre** (listage, glob, recherche, comptage des quotas) passe
par un `os.Root` ouvert sur le répertoire de session : même si un composant est
remplacé par un symlink entre la vérification et l'usage, la sortie de la racine
est impossible. Chaque racine est fermée avec l'opération.

**Écritures atomiques et quotas.** Un écrasement écrit dans
`.workspace/tmp/<uuid>.tmp` en mode `0600`, fait un `fsync`, ferme, puis renomme
sur la cible dans le même répertoire ; un lecteur ne voit jamais un fichier
partiel et un échec laisse le contenu précédent intact (le temporaire est
supprimé au mieux). Les ajouts sont une unique écriture `O_APPEND` plus `fsync`
sous le verrou exclusif de session, d'où un nombre d'octets exact en concurrence,
et un ajout est refusé s'il ferait croître le fichier au-delà de `MaxFileBytes`.
Les quotas (`MaxFileBytes`, `MaxSessionBytes`, `MaxFiles`) sont vérifiés avant la
mutation, tiennent compte du remplacement de la cible existante en parcourant le
répertoire de session à travers la racine (en ignorant `.git` et
`.workspace`), et sont documentés comme des garanties « au mieux » pour des
écrivains coopérants d'un même store.

**API Backend vs API paginée.** `LsInfo`, `Read`, `GrepRaw` et `GlobInfo`
implémentent `adk/filesystem.Backend` et renvoient `ErrResultTooLarge` au lieu de
tronquer silencieusement. `List`, `Glob` et `Search` sont les variantes bornées
destinées au modèle : `List` trie les noms de `ReadDir`, `Glob` parcourt en ordre
lexical avec `doublestar.Match` et s'arrête dès que `offset+limit+1` résultats
existent, et `Search` parcourt les fichiers (en ignorant symlinks, `.git`,
`.workspace`, binaires, non réguliers et trop volumineux), fusionne les fenêtres
de contexte qui se chevauchent et alimente un collecteur qui applique
`MaxPageEntries` et `MaxResultBytes`. Un résultat unique trop gros coupe son
contenu sur une frontière UTF-8 et positionne `truncated` ; un chemin n'est
jamais coupé. `ctx.Err()` est vérifié à chaque entrée parcourue.

**Adressage par contenu.** `Put` utilise `contentcomp.ContentKey` (aucun hachage
dupliqué), n'accepte que `sha256:<64 hex minuscules>`, le projette sur
`content/sha256/<hex>` et saute l'écriture quand le fichier existe déjà : il est
idempotent et sûr en concurrence. Comme toute écriture du store, il n'accepte que
du texte UTF-8 : un contenu NUL/binaire échoue avec `ErrBinaryContent` au moment
de l'écriture, donc une référence acceptée par `Put` est toujours récupérable.
`Get` ne vérifie `Ref.Size` que s'il est positif, car `contextopt.RestorePruned`
reconstruit la référence à partir de la seule clé.

**GC et cycle de vie.** `StartGC` (ou `StartGCWithInterval`) est un no-op pour un
TTL nul ou un intervalle non positif, balaie les enfants directs de `BaseDir`,
revérifie l'ancienneté sous le verrou d'écriture de session avant `RemoveAll`, et
s'arrête à l'annulation du contexte ou à `Close`. Chaque opération réussie — les
lectures incluses — touche le répertoire de session, donc le GC ne dépend jamais
des mtimes imbriqués. `Close` est idempotent, refuse le nouveau travail avec
`ErrClosed`, annule le GC, attend les opérations en cours (une porte d'opération
tenue en lecture face au verrou d'écriture de `Close`) et ne supprime que la
racine temporaire qu'il a lui-même créée.

**Pourquoi pas distribué.** Le remplacement atomique et les verrous
intra-processus ne fournissent ni transactions inter-pods ni quota partagé dur :
un PVC peut être écrit par d'autres processus. Les déploiements ajoutent des
quotas de volume, du chiffrement et un TTL nettement plus long que les sessions
actives ; la correction multi-processus ne repose que sur l'atomicité des
écritures et l'idempotence.
