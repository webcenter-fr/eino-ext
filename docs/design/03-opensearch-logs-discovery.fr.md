# Découverte des logs OpenSearch & pré-filtrage — Design technique

> **Périmètre :** les trois outils OpenSearch qui permettent à un LLM de
> découvrir la forme d'un index de logs avant de l'interroger, et qui réduisent
> le bruit des résultats de recherche : `opensearch_list_fields`,
> `opensearch_list_log_types` et `opensearch_search_logs`, ainsi que les helpers
> de découverte de champs partagés dans `libs/toolkit/osclient`.
>
> **Documents compagnons :**
> - [`02-eino-ext-shared-libraries.fr.md`](./02-eino-ext-shared-libraries.fr.md) —
>   les helpers partagés de `libs/toolkit` et la famille d'outils OpenSearch.
> - Usage composant : [`components/tool/opensearch/README.md`](../../components/tool/opensearch/README.md)
> - Plan d'implémentation : [`.opencode/plans/opensearch-logs-field-discovery.md`](../../.opencode/plans/opensearch-logs-field-discovery.md)
> - English: [`03-opensearch-logs-discovery.en.md`](./03-opensearch-logs-discovery.en.md)

---

## 1. Problème

Un outil de recherche générique donne au LLM une requête Lucene et un pattern
d'index. Sur de vrais index de logs, cela ne suffit pas :

1. le LLM ne sait pas **quels champs existent**, et surtout il ne sait pas si un
   champ est **indexé**. `event.original` (champ `text` avec `index: false`), les
   champs sous un objet déclaré `enabled: false` et les champs de métadonnées
   (`_id`, `_score`) ne peuvent pas être utilisés dans un `query_string` : la
   requête échoue ou retourne silencieusement tous les documents ;
2. le LLM ne sait pas **quels types de logs existent**. Filtrer
   `event.dataset:"nginx.access"` suppose de savoir que ce dataset existe ;
3. les résultats bruts sont **bruités** : la même erreur se répète des milliers
   de fois, seuls un timestamp, un pid, un UUID ou une IP changent. Déverser les
   hits bruts sature le contexte et masque les signaux forts.

Les outils décrits ici répondent à ces trois problèmes.

## 2. Architecture

```mermaid
flowchart TB
    subgraph agent["adk ChatModelAgent"]
        LLM["LLM"]
    end

    subgraph tools["components/tool/opensearch"]
        SEARCH["opensearch_search<br/>NewSearchTool"]
        LOGS["opensearch_search_logs<br/>NewLogsSearchTool"]
        FIELDS["opensearch_list_fields<br/>NewFieldDiscoveryTool"]
        TYPES["opensearch_list_log_types<br/>NewLogTypesTool"]
        ALL["NewAllTools<br/>factory"]
        PROMPTS["prompts/*.md<br/>go:embed guidance"]
    end

    subgraph shared["libs/toolkit/osclient"]
        DISC["DiscoverFields<br/>FieldInfo"]
        CLIENT["New (client v4)"]
    end

    OS[("OpenSearch<br/>_mapping · _field_caps · _search")]

    LLM --> SEARCH
    LLM --> LOGS
    LLM --> FIELDS
    LLM --> TYPES
    ALL -.-> SEARCH & LOGS & FIELDS & TYPES
    PROMPTS -.description.-> FIELDS & LOGS
    FIELDS --> DISC
    TYPES --> CLIENT
    LOGS --> SEARCH
    DISC --> CLIENT
    CLIENT --> OS
    SEARCH --> OS
```

Tous les outils partagent `osclient.Config` (URLs, Username, Password,
TLSSkipVerify) et sont **en lecture seule** : ils n'émettent que
`GET /<indices>/_mapping`, `GET /<indices>/_field_caps`,
`POST /<indices>/_search` et les endpoints PIT déjà utilisés par `SearchTool`.
Aucun endpoint mutant n'est atteignable.

## 3. Index cibles : configuration et surcharge par appel

Chaque outil prend son index cible dans sa **configuration**, et chaque
invocation peut la **surcharger** :

| Config | Champ | Utilisé par |
|---|---|---|
| `FieldDiscoveryConfig` | `DefaultIndex` | `opensearch_list_fields` |
| `LogTypesConfig` | `DefaultIndex` | `opensearch_list_log_types` |
| `SearchConfig` (embarqué dans `LogsSearchConfig`) | `DefaultIndex` | `opensearch_search`, `opensearch_search_logs` |
| `AllToolsConfig` | `DefaultIndex` | propagé aux quatre sous-configs par `NewAllTools` |

- `DefaultIndex` accepte un **pattern d'index avec wildcards** (`logs-*`,
  `app-logs-*`, `*`) et est validé dans le constructeur (`validate.Struct`
  d'abord, puis `validateIndexPattern`).
- Quand un appel fournit `indices`, il remplace la valeur configurée ; sinon la
  valeur configurée est utilisée.
- Un index ou un pattern par entrée de liste : plusieurs cibles s'expriment par
  plusieurs entrées `indices` (l'outil les joint par `,` après validation de
  chacune).

```mermaid
flowchart LR
    CFG["Config.DefaultIndex<br/>ex. logs-*"] --> RESOLVE{"params.indices<br/>fourni ?"}
    PARAMS["params.indices<br/>ex. app-logs-*"] --> RESOLVE
    RESOLVE -- oui --> USE1["utilise params.indices"]
    RESOLVE -- non --> USE2["utilise Config.DefaultIndex"]
    USE1 --> VALID["validateIndexPattern<br/>^[a-zA-Z0-9_*][a-zA-Z0-9._*-]*$"]
    USE2 --> VALID
    VALID --> REQ["GET /&lt;indices&gt;/_mapping<br/>GET /&lt;indices&gt;/_field_caps<br/>POST /&lt;indices&gt;/_search"]
```

## 4. Découverte de champs — `opensearch_list_fields`

`DiscoverFields` fusionne deux sources et calcule les drapeaux de chaque champ.

```mermaid
sequenceDiagram
    participant T as FieldDiscoveryTool
    participant O as osclient
    participant OS as OpenSearch

    T->>O: DiscoverFields(indices, fields, maxFields)
    O->>OS: GET /<indices>/_mapping
    OS-->>O: {index: {mappings: {properties: …}}}
    O->>OS: GET /<indices>/_field_caps?fields=…
    OS-->>O: {fields: {name: {type: {searchable, aggregatable, metadata_field}}}}
    O->>O: aplatit properties (objets, multi fields, enabled:false)
    O->>O: fusionne mapping ⟕ field_caps
    O-->>T: []FieldInfo trié par nom
    T->>T: filtres (prefix, filterableOnly), plafond (MaxFields), truncated
    T-->>T: {indices, fields, truncated}
```

### 4.1 Règles de détection

```mermaid
flowchart TD
    F["chemin du champ"] --> M{"mapping index:false<br/>ou ancêtre enabled:false ?"}
    M -- oui --> NOTIDX["indexed = false"]
    M -- non --> C{"présent dans _field_caps ?"}
    C -- non --> NOTIDX2["indexed = false<br/>aggregatable = false"]
    C -- oui --> S{"searchable ?"}
    S -- non --> NOTIDX
    S -- oui --> IDX["indexed = true<br/>aggregatable = _field_caps.aggregatable"]
    IDX --> META{"metadata_field ?"}
    META -- oui --> NF["filterable = false"]
    META -- non --> EN{"enabled ?"}
    EN -- non --> NF
    EN -- oui --> FL["filterable = true"]
```

| Drapeau | Règle |
|---|---|
| `indexed` | `_field_caps.searchable` **et** `mapping.index != false` **et** aucun ancêtre avec `enabled: false`. Un champ connu du mapping mais absent de `_field_caps` n'est cherchable nulle part : `indexed = false`. |
| `filterable` | `indexed && !metadata_field && enabled`. Seuls ces champs peuvent apparaître dans un `queryString` ou un filtre par terme. |
| `aggregatable` | `_field_caps.aggregatable` : vrai pour `keyword`, les numériques, `ip`, `date` ; faux pour un `text` analysé sans `fielddata`. |
| `enabled` | `false` quand le champ ou l'un de ses ancêtres déclare `enabled: false`. |
| `multi_fields` | La sous-map `fields` d'un nœud (`message.keyword`) est exposée comme sous-champ avec ses propres drapeaux, au lieu d'une entrée racine dupliquée. |
| `indices` / `non_searchable_indices` / `non_aggregatable_indices` | Union des listes de capacités par index : un champ peut être filtrable dans la plupart des index mais pas dans quelques-uns. |

Les conteneurs d'objets (nœuds de mapping avec `properties`) ne sont **pas**
listés : ils ne sont pas interrogeables.

### 4.2 Limites

- `MaxFields` (défaut 1000, plafond 5000) tronque la liste et positionne
  `truncated: true` ; le helper est interrogé pour un champ de plus afin que le
  drapeau soit exact.
- `fields` accepte des noms exacts et des patterns à wildcard (`event.*`) et est
  transmis à `_field_caps`, ce qui limite la taille de la réponse.

## 5. Types de logs — `opensearch_list_log_types`

Une seule recherche avec `size: 0`, `track_total_hits: true`, deux agrégations
`terms` (`event.dataset` et `service.type`, tous deux configurables), une fenêtre
temporelle optionnelle sur le champ de temps et un pré-filtre Lucene optionnel :

```mermaid
flowchart LR
    P["params<br/>indices, from/to, size, queryString"] --> Q["requête bool<br/>range(timeField) + query_string"]
    Q --> S["POST /&lt;indices&gt;/_search<br/>size 0 · deux aggs terms"]
    S --> R["aggregations.datasets<br/>aggregations.service_types"]
    R --> OUT["{indices, total_hits,<br/>datasets, service_types, window}"]
    S -. 400 fielddata .-> ERR["erreur prescriptive :<br/>le champ X n'est pas agrégeable,<br/>voir opensearch_list_fields, utiliser .keyword"]
```

Les buckets sont `{value, count}`. `size` vaut 20 par défaut et est plafonné à
100. Une erreur 400 d'OpenSearch causée par un champ non agrégeable (`text` sans
`fielddata`) est réécrite en message actionnable au lieu d'être remontée brute.

## 6. Recherche de logs à bruit réduit — `opensearch_search_logs`

`LogsSearchTool` enveloppe le `SearchTool` générique (mêmes `SearchParams`, même
pagination PIT) et post-traite les hits **avant** qu'ils n'atteignent le LLM.

```mermaid
flowchart TD
    A["params<br/>indices, queryString, from/to, sort, maxResults"] --> B["plafonne maxResults<br/>min(params, MaxRawResults)"]
    B --> C["scroll PIT<br/>(SearchTool.pitScroll)"]
    C --> D["pour chaque hit : extraire<br/>message, level, status, dataset, service, timestamp"]
    D --> E{"Normalize ?"}
    E -- oui --> F["NormalizeMessage<br/>TS · UUID · HEX · IP · N"]
    E -- non --> G["message brut"]
    F --> H["clé de groupe =<br/>message | level | service.name | event.dataset"]
    G --> H
    H --> I["agrégat :<br/>count, first/last seen, samples"]
    I --> J["ClassifySignal<br/>strong · info · weak"]
    J --> K["tri : strong d'abord,<br/>puis count décroissant"]
    K --> L["{total_raw, total_groups, groups}"]
```

### 6.1 Normalisation

`NormalizeMessage` remplace les parties volatiles d'un message par des jetons
stables, dans cet ordre : timestamps ISO8601/RFC3339 → `<TS>`, UUID → `<UUID>`,
identifiants hexadécimaux longs (≥ 16 caractères, `0x…`) → `<HEX>`, adresses IPv4
→ `<IP>`, epoch secondes/millis/micros → `<TS>`, nombres restants → `<N>` ; les
espaces sont normalisés. Deux lignes qui ne diffèrent que par une IP, un pid ou un
timestamp partagent donc la même clé et sont regroupées.

### 6.2 Classification des signaux

| Signal | Condition |
|---|---|
| `strong` | level ∈ {error, fatal, critical, panic, err} (insensible à la casse), **ou** statut HTTP ≥ 500, **ou** le message contient `exception`, `stack trace`, `panic`, `fatal`, `out of memory`, `segfault`, `oom`, `killed process` |
| `weak` | level ∈ {debug, trace, verbose} |
| `info` | tout le reste |

### 6.3 Contrat de sortie

```json
{
  "total_raw": 42,
  "total_groups": 1,
  "groups": [
    {
      "key": "connection refused to <IP>:<N> after <N> retries",
      "count": 40,
      "first_seen": "2024-05-01T10:00:00Z",
      "last_seen": "2024-05-01T10:29:59Z",
      "signal": "strong",
      "level": "error",
      "dataset": "nginx.error",
      "service_type": "web",
      "samples": ["connection refused to 10.0.0.12:5432 after 12 retries"]
    }
  ]
}
```

`key` est le message normalisé ; l'identité du groupe (clé de déduplication)
inclut aussi le level, le service name et le dataset, qui sont retournés comme
champs séparés. `samples` contient au plus `MaxSamplesPerGroup` messages bruts
(défaut 3). En mode streaming, un groupe est envoyé par ligne.

## 7. Guidage du LLM

Les descriptions d'outils sont une chaîne statique concaténée (avec
`fmt.Sprintf`) à un fichier Markdown embarqué via `//go:embed` :

| Fichier | Outil | Contenu |
|---|---|---|
| `prompts/fields_guidance.md` | `opensearch_list_fields` | Signification de `indexed` / `filterable` / `aggregatable` / `enabled` / `metadata_field` ; un champ `filterable: false` ne doit jamais entrer dans un `queryString` ; alternatives (`match` sur le champ analysé, post-filtrage côté outil, champ voisin `filterable`). |
| `prompts/logs_search_guidance.md` | `opensearch_search_logs` | Règles de pré-filtrage : découvrir d'abord, ne jamais filtrer un champ non indexé, découvrir les types de logs, toujours borner la fenêtre temporelle, signaux forts d'abord, interpréter les groupes plutôt que les échantillons, réduire la fenêtre si trop de résultats, n'agréger que des champs `aggregatable`. |

## 8. Erreurs, validation et limites

| Situation | Comportement |
|---|---|
| Index ou pattern inconnu sur `_mapping` (404) | Erreur enveloppée : `failed to get mappings for indices …` |
| Index inconnu sur `_field_caps` (404) | Le client renvoie une réponse vide : aucun champ, pas d'erreur |
| Mapping vide (`mappings: {}`) | Liste de champs vide, `No result found` au niveau de l'outil |
| Champ connu du `_mapping` mais absent de `_field_caps` | Listé avec `indexed: false` |
| Champ présent dans `non_searchable_indices` | `indexed` reflète les index cherchables ; la liste est exposée |
| Agrégation `terms` sur un champ `text` (400) | Erreur prescriptive nommant le champ, `opensearch_list_fields` et le sous-champ `.keyword` |
| Index/pattern ou nom de champ invalide | Rejeté **avant** toute requête : `^[a-zA-Z0-9_*][a-zA-Z0-9._*-]*$` pour les index, `^[a-zA-Z0-9_@.\-*]+$` pour les champs |
| Aucune deadline dans le contexte | Borné par la constante de package `defaultOpensearchTimeout` (30 s) |
| Volume | `MaxFields` ≤ 5000, `size` des aggs terms ≤ 100, `MaxRawResults` ≤ 5000, échantillons ≤ 20 par groupe |

Les secrets n'apparaissent jamais dans les sorties et les messages d'erreur HTTP
amont sont tronqués avant d'être retournés.

## 9. Checkup

`Check()` sonde, en lecture seule et pour chaque instance configurée :
`_cat/health`, `_mapping` (découverte de champs) et `_field_caps` (types de logs).
Les résultats sont `ok`, `limited` (accès accordé mais rien à signaler) ou
`error`, par composant : `opensearch`, `opensearch_search`,
`opensearch_list_fields`, `opensearch_list_log_types`.

## 10. Tests

Des tests unitaires table-driven couvrent les fonctions pures (`WalkMapping`,
`IsIndexedFromMapping`, `mergeFieldCaps`, `NormalizeMessage`, `ClassifySignal`,
`DedupLogs`, `lookupField`) et des faux serveurs `net/http/httptest` servent les
endpoints OpenSearch (`_mapping`, `_field_caps`, `_search`,
`_search/point_in_time`). Aucun test ne nécessite un cluster réel.

## 11. Plongées dans l'implémentation

- **`libs/toolkit/osclient/fields.go`** — `flattenMappings` parcourt l'arbre
  `properties` une fois par index et enregistre, pour chaque champ, le nœud et
  l'état « un ancêtre est désactivé » ; `collectMappingEntries` agrège ces
  parcours entre index (`indexed` et `enabled` sont OU-és, les noms d'index sont
  collectés) ; `buildFieldInfo` fusionne l'agrégat avec `mergeFieldCaps` (également
  OU-é entre les variantes de type rapportées par index) et calcule `filterable`.
  Les multi fields sont collectés séparément (`multiFieldNames`) afin d'être
  rattachés à leur parent au lieu d'être listés deux fois.
- **`components/tool/opensearch/opensearch_fields.go`** — résout les index cibles
  (params d'abord, puis `DefaultIndex`), valide les patterns d'index et de champs,
  transforme `prefix` en pattern de découverte `prefix*`, demande `MaxFields + 1`
  champs pour calculer `truncated` exactement, puis filtre et sérialise.
- **`components/tool/opensearch/opensearch_log_types.go`** — construit la requête
  avec `querydsl` (`NewRangeQuery` muté via son pointeur, car le builder renvoie
  des valeurs), lit les buckets avec `Aggregations.Terms(name)` et inspecte
  `*types.OpenSearchError` via `errors.As` pour réécrire les erreurs de fielddata.
- **`components/tool/opensearch/opensearch_logs_search.go`** — `searchGroups`
  plafonne `MaxResults` avec `MaxRawResults`, parcourt le PIT via
  `SearchTool.pitScroll`, convertit chaque hit avec `searchHitToMap`, puis appelle
  `dedupLogs` avec les options configurées (`Dedup` et `Normalize` sont des
  `*bool` pour que leur défaut soit `true` sans perdre la possibilité de les
  désactiver).
- **`components/tool/opensearch/check.go`** — une sonde par endpoint de lecture,
  chacune projetée en `ok` / `limited` / `error`, si bien qu'un opérateur voit
  quelle permission manque.
