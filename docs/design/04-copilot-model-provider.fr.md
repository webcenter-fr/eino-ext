# Fournisseur de modèle Copilot — Conception technique

> **Périmètre :** `components/model/copilot` — le `model.ChatModel` GitHub
> Copilot (et le modèle d'embeddings) qui dialogue avec l'API GitHub Copilot :
> échange de jeton, résolution de l'URL de base, résolution des capacités,
> routage d'endpoint (`/chat/completions` vs `/responses`), jetons de session de
> modèle, résolution du modèle auto, Copilot Fusion, règles de température et de
> raisonnement, et gestion des erreurs.
>
> **Documents compagnons :**
> - Usage du composant : [`components/model/copilot/README.md`](../../components/model/copilot/README.md)
> - Bibliothèques partagées : [`02-eino-ext-shared-libraries.fr.md`](./02-eino-ext-shared-libraries.fr.md)
> - English: [`04-copilot-model-provider.en.md`](./04-copilot-model-provider.en.md)

---

## 1. Problème

L'API GitHub Copilot est une surface compatible OpenAI avec trois couches
supplémentaires qu'un client OpenAI standard ne modélise pas :

1. **Indirection d'authentification.** Un identifiant GitHub doit être converti
   en jeton Copilot de courte durée (ou utilisé directement, selon son préfixe),
   et l'hôte de l'API dépend de l'abonnement.
2. **Deux endpoints d'inférence aux corps différents.** `/chat/completions`
   (`messages`) et `/responses` (`input`) sont pris en charge, mais **pas par
   tous les modèles** : les `supported_endpoints` du catalogue décident. Envoyer
   un modèle sur le mauvais endpoint produit un 400, tout comme envoyer
   `temperature` à un modèle de raisonnement.
3. **Jetons de session de modèle.** Les modèles premium exigent un JWT
   `Copilot-Session-Token` obtenu via `POST /models/session` avec une liste
   `model_hints`. Le serveur refuse la demande de session lorsque le modèle
   indiqué est absent de sa liste `available_models` — exactement le cas de la
   famille GPT-6.x, pourtant joignable sur `/chat/completions`.

Le rôle du fournisseur est de résoudre tout cela de manière déterministe, à
chaque appel, avec une source de vérité unique pour les cinq décisions
« supporter un modèle » : endpoint, température, jeton de session, efforts de
raisonnement et reconnaissance de Fusion.

## 2. Architecture

```mermaid
flowchart TB
    subgraph app["Application / adk"]
        CALL["Generate / Stream"]
    end

    subgraph provider["components/model/copilot"]
        NEW["NewCopilotChatModel"]
        AUTH["token.go<br/>DetectTokenKind · exchange · refresh"]
        CAP["model_capabilities.go<br/>resolveCapability"]
        SESS["session.go<br/>needsSessionToken · ensureSessionToken"]
        ROUTE["copilot_chat.go<br/>useResponsesAPI"]
        CHAT["copilot_chat.go + copilot_stream.go<br/>/chat/completions"]
        RESP["copilot_responses.go + copilot_responses_stream.go<br/>/responses"]
        FUS["fusion.go<br/>POST /auto"]
        AUTO["session.go<br/>ensureAutoModel"]
        MODELS["models.go<br/>GET /models"]
    end

    GH[("github.com<br/>/copilot_internal")]
    API[("api.*.githubcopilot.com")]

    CALL --> NEW
    NEW --> AUTH
    AUTH --> GH
    CALL --> CAP
    CAP --> MODELS
    CALL --> SESS
    SESS --> API
    CALL --> ROUTE
    ROUTE --> CHAT
    ROUTE --> RESP
    CALL --> AUTO
    CALL --> FUS
    CHAT --> API
    RESP --> API
    FUS --> API
    AUTO --> API
```

`CopilotModel` détient : l'`baseURL` résolue, un jeton bearer protégé
(`lockedToken`) avec rafraîchissement d'arrière-plan optionnel, un jeton de
session protégé (`sessionToken`) avec rafraîchissement optionnel, un catalogue de
modèles chargé paresseusement (`modelsCache`), la résolution auto/Fusion en cache
(`autoModel`), et un logger qui par défaut jette les logs afin que le modèle ne
panique jamais sur `nil`.

## 3. Authentification et résolution de l'URL de base

| Identifiant | Détecté comme | Comportement |
|---|---|---|
| `Config.CopilotToken` | — | Utilisé directement comme jeton bearer ; pas d'échange, pas de rafraîchissement. `BaseURL` par défaut = `ResolveBaseURL(EnterpriseURL)`. |
| `gho_…` | `TokenKindCopilotOAuth` | Utilisé directement comme jeton bearer ; pas d'échange, pas de rafraîchissement. |
| `github_pat_…` | `TokenKindFineGrainedPAT` | Validé via `GET /copilot_internal/user`, puis utilisé **directement** comme jeton Copilot (l'endpoint d'échange renvoie 403 pour les PAT fine-grained). Requiert la permission « Copilot Requests ». |
| `ghp_…` / inconnu | `TokenKindClassicPAT` | Échangé via `POST /copilot_internal/v2/token` contre un jeton Copilot de courte durée ; une goroutine de rafraîchissement est lancée (rafraîchissement `refreshBufSecs = 60s` avant expiration, minimum `refreshMinSecs = 1s`, backoff exponentiel `15s → 600s` avec gigue `±15s`). |

Ordre de résolution de l'URL de base (`ResolveBaseURL` / réponse d'échange) :

1. un `Config.BaseURL` explicite ;
2. la valeur `endpoints.api` renvoyée par l'échange de jeton ;
3. `https://copilot-api.<EnterpriseURL>` lorsque `EnterpriseURL` est défini ;
4. la valeur par défaut `https://api.individual.githubcopilot.com`.

`DetectPlan` dérive un `Plan` de diagnostic (`free`/`individual`/`business`/
`enterprise`) à partir de l'hôte résolu. Il ne pilote jamais le routage.

## 4. Résolution des capacités

`Capability` est la source de vérité exportée :

```go
type Capability struct {
    UsesResponses     bool     // prefer /responses over /chat/completions
    OmitTemperature   bool     // reasoning: never send temperature
    NeedsSessionToken bool     // acquire Copilot-Session-Token before the call
    ReasoningEfforts  []string // allowed reasoning_effort values (empty = unknown)
    Fusion            bool     // model ID is the Fusion routing sentinel
}
```

`resolveCapability(modelID, catalog)` consulte trois couches, dans l'ordre :

```mermaid
flowchart TB
    START["resolveCapability(modelID, catalog)"] --> C{"entrée de catalogue avec<br/>supported_endpoints ?"}
    C -- oui --> CC["catalogCap :<br/>UsesResponses = /responses ∈ endpoints<br/>OmitTemperature = SupportsReasoning ∧ ¬grok<br/>NeedsSessionToken = needsSessionToken(id)<br/>ReasoningEfforts = liste du catalogue"]
    C -- non --> T
    CC --> T{"correspondance knownModelRules ?<br/>(ID exact, puis premier préfixe)"}
    T -- oui --> TC["tableCap = ruleToCapability(rule)"]
    T -- non --> H
    TC --> M{"catalogCap ≠ nil ∧ tableCap ≠ nil ?"}
    M -- oui --> MERGE["merged = *catalogCap<br/>OmitTemperature = catalogue ∨ table<br/>si rule.Pin : UsesResponses/NeedsSessionToken = table<br/>ReasoningEfforts = catalogue, sinon table"]
    M -- "non, catalogue seul" --> RETC["return *catalogCap"]
    M -- "non, table seule" --> RETT["return *tableCap"]
    H["heuristique historique :<br/>wouldUseResponses · isReasoningModel · needsSessionToken · IsFusionModel"] --> RETH["return capability heuristique"]
    MERGE --> OUT["Capability"]
    RETC --> OUT
    RETT --> OUT
    RETH --> OUT
```

Deux écarts assumés par rapport à « le catalogue gagne toujours » :

- **`OmitTemperature` est un union (OU logique)** avec la règle de table : une
  régression du catalogue (`SupportsReasoning: false` pour un modèle de
  raisonnement) ne peut pas réactiver `temperature` et réintroduire un 400.
- **Les règles épinglées (`Pin`) gagnent sur le catalogue** pour
  `UsesResponses` et `NeedsSessionToken`. `capabilityRule.Pin` est positionné
  pour les préfixes `gpt-6` et `gpt-5.6` : ces familles fonctionnent sur
  `/chat/completions` sans jeton de session, quels que soient les
  `supported_endpoints` annoncés (parité OpenCode v2). `Pin` reste interne à la
  table de secours et **ne fait pas** partie de la structure `Capability`
  exportée.

`knownModelRules` est la table de secours déclarative (`gpt-6`, `gpt-5.6`,
`grok-`, `mai-code-`, `kimi-`, et la sentinelle exacte `fusion`). Les règles de
préfixe sont « premier gagnant », donc les préfixes les plus spécifiques doivent
venir en premier. Un nouveau modèle est supporté en ajoutant une ligne, pas en
modifiant des expressions régulières dispersées.

## 5. Routage d'endpoint

```mermaid
flowchart LR
    RM["ID de modèle résolu"] --> FUS{"IsFusionModel ?"}
    FUS -- oui --> AUTOFLOW["flux /auto → modèle concret"]
    FUS -- non --> CAPQ{"resolveCapability(modelID, cache).UsesResponses ?"}
    CAPQ -- non --> CHAT["POST /chat/completions"]
    CAPQ -- oui --> FORCE{"ForceChatCompletions ?"}
    FORCE -- "non" --> RESP["POST /responses"]
    FORCE -- "oui, catalogue a /chat/completions" --> CHAT
    FORCE -- "oui, catalogue responses-only" --> WARN["warn + POST /responses"]
```

Résultats de routage par famille :

| Famille | Endpoint | Jeton de session |
|---|---|---|
| `gpt-6*`, `gpt-5.6*` | `/chat/completions` (épinglé sur le catalogue) | non requis |
| `gpt-5`, `gpt-5.4-nano`, `gpt-5.4-mini`, `gpt-5.5`, autres `gpt-5.x` | `/responses` (sauf `gpt-5-mini*`, qui préfère chat) | requis |
| `grok-*` | `/responses` | requis |
| `mai-code-*`, `kimi-*` | `/chat/completions` | requis |
| Claude, Gemini, `gpt-4*` | `/chat/completions` | non requis |
| `fusion` | `/auto` (jamais chat/responses directement) | requis |

Il n'y a **aucun basculement** entre les deux endpoints par appel : le routage
est déterministe. Si `/chat/completions` rejette un modèle `gpt-6*` avec l'erreur
transitoire « model not available for integrator », `sendChatRequest` réessaie
deux fois avec backoff et ferme les connexions inactives entre les tentatives ;
après épuisement, l'erreur est renvoyée telle quelle.

## 6. Flux du jeton de session

```mermaid
sequenceDiagram
    participant App
    participant M as CopilotModel
    participant API as Copilot API

    App->>M: Generate(modelID)
    M->>M: needsSessionToken(modelID) ?
    alt jeton requis (gpt-5.x, grok, mai-code, kimi, fusion)
        M->>API: POST /models/session {"auto_mode":{"model_hints":[modelID]}}
        API-->>M: {session_token, expires_at, selected_model, available_models}
        M->>M: mise en cache + goroutine de rafraîchissement
        M->>API: appel d'inférence + en-tête Copilot-Session-Token
    else GPT-6*/GPT-5.6*, Claude, Gemini
        Note over M: no-op : aucune demande de session, aucun en-tête
        M->>API: POST /chat/completions
    end
```

`needsSessionToken` combine le garde numérique et la table déclarative :

1. `N ≥ 6` → `false` (GPT-6+ fonctionne sur `/chat/completions`, parité OpenCode v2) ;
2. `N == 5` → `true`, sauf si une règle **épinglée** correspond à l'ID
   (`gpt-5.6*` → `false`) ;
3. sinon le `NeedsSessionToken` de la règle de table correspondante, sinon `false`.

Sauter la demande de session est ce qui rend la famille GPT-6.x utilisable : le
rejet côté serveur (« Requested model not available for session ») survient
parce que `model_hints` nomme un modèle absent de `available_models`. Aucun code
client ne valide contre `available_models` : `sessionResponse.AvailableModels`
est **uniquement diagnostique** et n'est jamais utilisé pour rejeter un modèle.
`setCommonRequestHeaders` envoie toujours `Copilot-Session-Token` lorsqu'un jeton
existe (`Config.SessionToken` préconfiguré, ou jeton propagé par auto/Fusion), ce
qui est inoffensif pour la famille GPT-6.

## 7. Mode auto et Copilot Fusion

- **Auto** (`resolveModel` renvoie `auto`) : `ensureAutoModel` appelle
  `POST /models/session` avec des `model_hints` **vides** afin que l'API choisisse
  un modèle selon la disponibilité de l'appelant, puis met en cache
  `selected_model` + `session_token` + `expires_at` et rafraîchit en arrière-plan.
  L'ID résolu est injecté via `model.WithModel` pour que le routage et la
  construction du corps voient un modèle concret. Les appelants concurrents sont
  sérialisés par `autoMu` (double vérification du verrou) ; une résolution proche
  de l'expiration est résolue à nouveau.
- **Fusion** (sentinelle `fusion`) : `resolveFusion` poste sur l'endpoint non
  documenté `POST /auto` avec `{tier, fusion: true, prompt}` où le `FusionTier`
  public (`standard`/`high`/`max`, défaut `standard`) est mappé vers le tier
  interne (`balance`/`hydrafusion`/`hydrafusion-max`). La réponse est stockée avec
  la même machinerie (`autoModelResolution`) et rafraîchie à l'identique. Fusion
  n'est reconnu que par ID exact (`IsFusionModel`) ; les variantes `fusion-*`
  sont traitées comme des modèles inconnus.

Les deux flux propagent le jeton de session vers le champ partagé, de sorte que
la logique d'en-tête existante le récupère sans modification. Lorsqu'ils
résolvent un modèle `gpt-6*`, la règle épinglée route tout de même l'appel
d'inférence vers `/chat/completions`.

## 8. Température et raisonnement

- `OmitTemperature` décide de l'envoi de `temperature`. GPT-5.x, GPT-6*,
  GPT-5.6*, MAI Code, Kimi, Claude, Gemini et Fusion l'omettent ; Grok et la
  famille `gpt-4*` la conservent. La sémantique d'union du §4 protège l'omission.
- `reasoning_effort` est envoyé sur **les deux** endpoints (`reasoning_effort`
  dans le corps chat, le champ équivalent sur `/responses`) et est validé contre
  la liste `ReasoningEfforts` du catalogue avant l'appel HTTP lorsque le
  catalogue est en cache (`validateReasoningEffort`) ; sans catalogue, la
  validation est ignorée car les listes de la table de secours sont
  best-effort. La table liste `minimal, low, medium, high, xhigh` pour les règles
  GPT-6/GPT-5.6.
- Images : `URL` > `Base64Data` > `FileID`. `FileID` correspond à
  `input_image.file_id`, qui n'existe **que** sur `/responses` ; une image
  `FileID` seule sur un modèle routé chat (y compris GPT-6*) échoue
  immédiatement avec `copilot: image FileID requires the /responses endpoint`.

## 9. Gestion des erreurs

| Cas | Comportement |
|---|---|
| Aucun identifiant | Erreur de construction : « at least one of GitHubToken or CopilotToken must be set ». |
| 401/403 à l'échange/validation | Erreur de construction enveloppée avec contexte ; un 5xx/réseau transitoire sur la sonde de PAT fine-grained est journalisé puis ignoré pour laisser le premier appel API révéler la vraie erreur. |
| Échec d'acquisition de session pour une famille qui en a besoin | Erreur dure enveloppée `copilot: failed to acquire session token for model "<id>"` — aucun déclassement silencieux. |
| `/auto` refuse (non-200, `selected_model` vide, `session_token` vide) | Erreur explicite (`copilot: failed to resolve Fusion model` / `... auto model`). |
| « model not available » sur `/chat/completions` | 2 réessais avec backoff `2s`/`4s` et `CloseIdleConnections()` entre les tentatives, puis l'erreur est renvoyée. |
| ID de modèle vide | Rejeté dans `buildChatRequest`/`buildResponsesRequest` avec un message indiquant `Config.Model`, `model.WithModel`, `auto` ou `fusion`. |
| Réponse non-200 | L'erreur contient le statut et un aperçu du corps caviardé et tronqué (≤500 caractères). |

## 10. Tests

Les tests unitaires sont dans le paquet (`package copilot`) et utilisent des
serveurs `httptest` :

- matrices de résolution des capacités (`TestResolveCapability_*`, y compris le
  caractère épinglé de `gpt-6*`/`gpt-5.6*` sur un catalogue `/responses` seul),
- routage (`TestUseResponsesAPI*`, `TestWouldUseResponses`),
- exigence de session (`TestNeedsSessionToken`),
- `Generate`/`Stream` de bout en bout contre des serveurs `/chat/completions`
  factices qui font échouer le test si `POST /models/session` est appelé ou si un
  en-tête de session est envoyé (`TestGenerate_GPT6Luna_ChatCompletionsNoSession`,
  `TestStream_GPT6_ChatCompletionsNoSession`),
- omission de la température dans le corps marshalé
  (`TestTemperatureOmittedInMarshalledBody`),
- flux auto et Fusion (`TestResolveFusionAuto`, `auto_model_test.go`),
- gestion des jetons et détection du plan (`token_test.go`, `plan_test.go`).

Les tests d'intégration (`-tags=integration`) nécessitent de vrais identifiants
Copilot, sont activés par `COPILOT_INTEGRATION=1` et sont exclus de `make test`.

## 11. Plongées dans l'implémentation

- **`resolveCapability` (`model_capabilities.go`).** Met l'ID en minuscules et le
  trim une seule fois, construit `catalogCap` via `findCatalogModel` (insensible
  à la casse et aux espaces ; ignoré si `supported_endpoints` est vide), construit
  `tableCap` via `lookupRule`, puis fusionne. `tableRule` est conservé comme
  pointeur vers la règle correspondante pour que la branche de fusion puisse lire
  `Pin`. La tranche `ReasoningEfforts` retournée peut aliaser l'entrée du
  catalogue : les appelants ne doivent pas la modifier.
- **`useResponsesAPI` (`copilot_chat.go`).** Court-circuite sur Fusion, consulte
  `resolveCapability` avec le catalogue en cache, puis applique
  `ForceChatCompletions` seulement si `catalogHasChatCompletions` l'autorise (les
  modèles inconnus renvoient `true` pour ne pas désactiver silencieusement le
  drapeau).
- **`needsSessionToken` (`session.go`).** Teste `gptModelNumber` (regexp
  `^gpt-(\d+)`, donc `gpt-6.1` → `6`) avant la table, c'est pourquoi l'exception
  `gpt-5.6` est exprimée comme « règle épinglée dans la branche `N == 5` ».
  `ensureSessionToken` court-circuite lorsqu'aucun jeton n'est nécessaire, sort
  immédiatement si `sessionMu` est `nil` (construction directe dans les tests), et
  utilise une double vérification du verrou autour de `sessionMu` pour que des
  premiers appels concurrents n'émettent qu'une seule demande de session.
- **`startSessionRefresh` / `startAutoModelRefresh`.** Dorment jusqu'à
  `expires_at - now - 60s` (minimum `1s`), puis rafraîchissent ; en cas d'échec,
  réessayent avec un backoff exponentiel plafonné à `600s` plus une gigue
  `±15s`. Chaque nouvelle résolution annule la goroutine précédente
  (`cancelSessionRefresh`, `cancelAutoRefresh`) pour éviter toute fuite.
- **`setCommonRequestHeaders`.** Positionne toujours `X-Client-Machine-Id` et
  `Copilot-Session-Token` uniquement lorsque le jeton de session partagé est non
  vide — c'est ce qui fait fonctionner correctement un jeton préconfiguré, un
  jeton auto/Fusion et l'absence de jeton (GPT-6*) sans branchement par famille.
- **Boucle de réessai (`sendChatRequest`).** Marshalise une fois, puis boucle
  jusqu'à trois tentatives ; seul `isModelNotAvailableError` est réessayé.
  `CloseIdleConnections()` entre les tentatives force un nouveau dial TCP pour
  qu'un réessai puisse atterrir sur un autre backend que celui désynchronisé.
- **`Check` (`check.go`).** Rapporte le chemin de jeton emprunté (échange ignoré
  pour `CopilotToken`, bearer direct pour les PAT fine-grained, échange sinon),
  l'URL de base et le plan résolus, puis une sonde `GET /models` — en réutilisant
  exactement les mêmes helpers que la construction, si bien qu'un check vert
  implique un modèle constructible.
