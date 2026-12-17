# Contrato canonico de provedores LLM

Versao do contrato: `middlewareauth.llm.v1`.

Este arquivo e a fonte de verdade para aplicacoes que consomem o `middlewareAuth` por HTTP ou MCP. Os exemplos completos e prontos para fixture estao em [`examples/llm-http-payloads.json`](./examples/llm-http-payloads.json).

Este catalogo inclui providers conversacionais, como Claude API e OpenRouter. Modelos de decisao tipada, como TypeSafe Jev e OpenRouter Jev, usam o contrato separado [`DECISION_PROVIDER_CONTRACT.md`](./DECISION_PROVIDER_CONTRACT.md) e nao aparecem em `llm/providers`.

## Limite de responsabilidade

Cada projeto tem que funcionar sozinho. O `middlewareAuth` melhora a integracao entre os projetos, mas nunca pode ser dependencia bloqueante para build, testes ou funcionalidades locais de uma aplicacao consumidora.

O `middlewareAuth` e a caixa-preta responsavel por:

- autenticar e armazenar credenciais por `providerId + projectId + profileId`;
- fazer refresh, quando suportado;
- escolher e chamar o adapter interno do provider;
- proteger tokens e API keys;
- normalizar catalogo, status, login, resposta e erros.

A aplicacao consumidora e responsavel por:

- configurar apenas `baseURL`, token interno, `projectId`, `providerId` e `profileId`;
- montar a experiencia usando o catalogo e as capabilities publicas;
- decodificar o envelope generico e converte-lo para seu dominio;
- manter fluxo local/fallback quando o middleware estiver ausente ou indisponivel.

O consumidor nao deve conhecer rotas como `/codex`, `/lmstudio` ou `/auth/openai`, nem formatos nativos dos providers. Essas rotas continuam disponiveis apenas para compatibilidade com clientes legados.

## Convencoes HTTP

Base local padrao:

```text
http://127.0.0.1:18787
```

Toda rota de projeto exige:

```http
Authorization: Bearer <MIDDLEWARE_CLIENT_TOKEN>
Accept: application/json
```

Requests com corpo tambem usam `Content-Type: application/json`. `projectId`, `profileId` e `providerId` sao identificadores em minusculas, sem espacos. Todos os timestamps sao Unix epoch em milissegundos.

## Campos estaveis

Enquanto `contractVersion` continuar em `middlewareauth.llm.v1`, estes nomes e
significados sao estaveis: `providerId`, `projectId`, `profileId`,
`available`, `authenticated`, `status`, `loginSessionId`, `events`, `responseId`, `usage`,
`outputText`, `outputContract.id`, `outputContract.schemaHash`,
`outputContract.strict`, `outputContract.jsonSchema`, `error.code` e
`error.message`. Campos opcionais podem ser
omitidos quando nao se aplicam. Clientes precisam ignorar campos de resposta
desconhecidos para aceitar adicoes compativeis no v1.

Mudanca de nome, tipo ou semantica de um campo estavel exige nova versao major
do contrato. A ordem de propriedades JSON e a ordem dos providers nao fazem
parte do contrato.

## Valores provider-specific e metadata

Valores de `models[].id`, `models[].reasoningEfforts[]`,
`models[].serviceTiers[]`, `auth.modes[]`, descritores de `auth.fields`,
`model`, `accountId`, `baseUrl`, `email` e `planType` podem variar por provider.
O cliente descobre esses valores pelo catalogo e nao deve codificar regras como
`if providerId == "lmstudio"`.

`authFields` e o unico container de entrada para valores dinamicos de
autenticacao. `extra` e um escape hatch provider-specific para inferencia; ele
nao pode sobrescrever campos estaveis e so deve ser usado quando uma capability
ou documentacao do adapter exigir. `metadata` fica reservado como container de
saida para extensoes futuras: suas chaves internas nao sao estaveis e o cliente
nao pode depender delas para o fluxo principal. O runtime atual nao precisa
emitir `metadata`.

## Catalogo

```http
GET /v1/projects/{projectId}/llm/providers?profileId={profileId}
```

Resposta enquanto pendente:

```json
{
  "providerId": "openai",
  "projectId": "pockettrace",
  "profileId": "default",
  "loginSessionId": "sess_123",
  "mode": "device_code",
  "status": "pending",
  "authenticated": false,
  "verificationUrl": "https://auth.example/device",
  "userCode": "ABCD-EFGH",
  "expiresAt": 1780000000000
}
```

Enquanto o status for `pending`, o polling repete `authUrl` ou o par
`verificationUrl`/`userCode` retornado na criacao. Isso permite que clientes
reconstruam a interface depois de refresh, reabertura da tela ou perda da
resposta inicial. Esses campos somem ao concluir, falhar ou expirar a sessao.

Resposta concluida:

```json
{
  "contractVersion": "middlewareauth.llm.v1",
  "providers": [
    {
      "id": "openai",
      "title": "OpenAI",
      "auth": {
        "required": true,
        "modes": ["oauth", "device_code"],
        "defaultMode": "device_code",
        "fields": []
      },
      "defaults": {
        "profileId": "default",
        "model": "gpt-5.6-sol"
      },
      "models": [
        {
          "id": "gpt-5.6-sol",
          "title": "GPT-5.6-Sol",
          "defaultReasoningEffort": "low",
          "reasoningEfforts": [
            { "id": "low", "title": "low" },
            { "id": "medium", "title": "medium" },
            { "id": "high", "title": "high" },
            { "id": "xhigh", "title": "xhigh" },
            { "id": "max", "title": "max" },
            { "id": "ultra", "title": "ultra" }
          ],
          "serviceTiers": [
            { "id": "priority", "title": "Fast", "description": "1.5x speed, increased usage" }
          ]
        },
        {
          "id": "gpt-5.6-luna",
          "title": "GPT-5.6-Luna",
          "defaultReasoningEffort": "medium",
          "reasoningEfforts": [
            { "id": "low", "title": "low" },
            { "id": "medium", "title": "medium" },
            { "id": "high", "title": "high" },
            { "id": "xhigh", "title": "xhigh" },
            { "id": "max", "title": "max" }
          ],
          "serviceTiers": [
            { "id": "priority", "title": "Fast", "description": "1.5x speed, increased usage" }
          ]
        }
      ],
      "capabilities": {
        "stream": true,
        "refresh": true,
        "intelligence": true,
        "reasoningEffort": true,
        "serviceTier": true,
        "outputContract": true,
        "systemInstructions": true,
        "tools": false,
        "store": true
      }
    }
  ]
}
```

A UI deve derivar os controles de `auth`, `auth.fields`, `defaults`, `models` e `capabilities`; nao deve condicionar comportamento ao nome do provider. Um field descreve `id`, `title`, `type`, `required` e `secret`. Para cada model, `reasoningEfforts` publica as opcoes aceitas e `serviceTiers` publica modos adicionais como `Fast`. O catalogo OpenAI tenta buscar esses dados no backend usando o `profileId` autenticado e usa o catalogo local apenas como fallback. `models` pode estar vazio, especialmente para providers locais. Nesse caso, aceite um model informado pelo usuario.

Semantica das capabilities:

| Campo | Quando `true` |
| --- | --- |
| `stream` | O adapter pode pedir streaming ao provider; a resposta HTTP continua sendo um JSON normalizado e agregado. |
| `refresh` | A UI pode exibir acao de refresh. |
| `intelligence` | A UI pode enviar o seletor livre `intelligence`. |
| `reasoningEffort` | A UI pode enviar `reasoning` ou o alias MCP `reasoningEffort`. |
| `serviceTier` | A UI pode enviar um ID publicado em `models[].serviceTiers`; omitir usa o tier padrao. |
| `outputContract` | O adapter aceita o envelope portavel `outputContract` e traduz para o wire do provider. O modelo ainda pode rejeitar structured output. |
| `systemInstructions` | A UI pode enviar `instructions`. |
| `tools` | A UI pode enviar `tools`. |
| `store` | A UI pode oferecer o controle `store`. |

Se uma capability for `false`, o consumidor nao deve exibir nem enviar o
controle correspondente. O catalogo completo dos providers atuais esta no
fixture versionado e e comparado automaticamente com o runtime pelos testes.

## Login

```http
POST /v1/projects/{projectId}/llm/login
```

OAuth ou device code:

```json
{
  "providerId": "openai",
  "profileId": "default",
  "mode": "device_code"
}
```

API key configurada no middleware:

```json
{
  "providerId": "lmstudio",
  "profileId": "default",
  "mode": "api_key",
  "authFields": {
    "baseUrl": "http://127.0.0.1:1234",
    "apiKey": "<secret>"
  }
}
```

Claude API e OpenRouter seguem o mesmo formato:

```json
{"providerId":"anthropic","profileId":"default","mode":"api_key","authFields":{"apiKey":"<secret>","workspaceId":"wrkspc_exemplo"}}
```

```json
{"providerId":"openrouter","profileId":"default","mode":"api_key","authFields":{"apiKey":"<secret>"}}
```

O `workspaceId` Claude e opcional para chaves vinculadas a um workspace e obrigatorio para chaves de multiplos workspaces. As chaves sao verificadas por `GET /v1/models?limit=1` na Anthropic e `GET /api/v1/key` no OpenRouter antes da persistencia criptografada. `models` fica vazio no catalogo desses dois providers: o consumidor informa o ID do modelo disponivel para sua conta. No OpenRouter o formato usual e `autor/modelo`.

Regra de autenticacao: somente `openai` oferece login por assinatura (`oauth` ou `device_code`). `anthropic` (Claude) e `openrouter` oferecem apenas `api_key`; requests de login desses providers com outro `mode` recebem `ERR_LLM_REQUEST_INVALID`. O `providerId: "anthropic"` usa chave da Claude Console. Credenciais de assinatura Claude nao entram no middleware, conforme a [documentacao da Anthropic](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use).

Resposta pendente:

```json
{
  "providerId": "openai",
  "projectId": "pockettrace",
  "profileId": "default",
  "loginSessionId": "sess_123",
  "mode": "device_code",
  "status": "pending",
  "authenticated": false,
  "verificationUrl": "https://auth.example/device",
  "userCode": "ABCD-EFGH",
  "expiresAt": 1780000000000
}
```

`authFields` recebe os valores dos IDs publicados pelo catálogo e permite adicionar providers sem mudar o cliente. Campos com `secret=true` devem existir apenas na memoria necessaria para enviar o request e nunca devem ser persistidos pelo frontend, incluidos em URL, log ou telemetria. Dependendo do modo, podem existir `authUrl`, `verificationUrl`, `userCode`, `baseUrl`, `accountId`, `modelCount` e `savedAt` na resposta. `apiKey`, access token e refresh token nunca voltam.

## Status da sessao de login

```http
GET /v1/projects/{projectId}/llm/login-sessions/{loginSessionId}?providerId={providerId}&profileId={profileId}
```

Resposta:

```json
{
  "providerId": "openai",
  "projectId": "pockettrace",
  "profileId": "default",
  "loginSessionId": "sess_123",
  "mode": "device_code",
  "status": "authenticated",
  "authenticated": true,
  "expiresAt": 1780000000000,
  "completedAt": 1779999900000
}
```

Valores atuais de `status`: `pending`, `authenticated`, `expired` e `failed`.
Nos dois ultimos casos, a resposta inclui `error` ja normalizado para um codigo
`ERR_LLM_*`; o consumidor nunca precisa tratar `ERR_LOGIN_*` ou erros nativos do
provider. Exemplos de todos os estados estao no fixture versionado.

## Status da credencial

```http
GET /v1/projects/{projectId}/llm/status?providerId={providerId}&profileId={profileId}
```

O status é local e isolado por `projectId`, `providerId` e `profileId`. O campo
`available` indica que o middleware encontrou e leu a credencial salva.
`authenticated` indica que existe um acesso preenchido e válido pelo prazo
registrado. A consulta não faz refresh nem verifica a conexão com o provedor.

| Estado da credencial | `available` | `authenticated` |
| --- | --- | --- |
| Ausente | `false` | `false` |
| Salva com acesso vencido | `true` | `false` |
| Salva com acesso válido | `true` | `true` |

Para OAuth, o acesso vence quando `expires` é menor ou igual ao horário atual
em milissegundos Unix. Sem um prazo válido, o acesso também fica inautivo.
Uma chave de API sem vencimento registrado continua válida localmente.
Revogações remotas só podem ser detectadas ao falar com o provedor.
Erros de leitura ou descriptografia continuam sendo erros HTTP.

Se o acesso venceu e o provedor anuncia `capabilities.refresh`, o cliente
pode tentar renovar antes de pedir login. O resultado de uma sessão de login
descreve aquela tentativa. Consulte o status da credencial para saber se o
acesso continua válido. As rotas legadas `auth/openai/status` e
`auth/lmstudio/status` usam os mesmos dois campos.

Exemplo de acesso vencido

```json
{
  "available": true,
  "authenticated": false,
  "providerId": "openai",
  "projectId": "pockettrace",
  "profileId": "default",
  "accountId": "account-123",
  "email": "user@example.com",
  "planType": "plus",
  "expires": 1780000000000
}
```

`accountId`, `email`, `planType`, `baseUrl` e `expires` sao opcionais.

## Refresh

```http
POST /v1/projects/{projectId}/llm/refresh
```

Request:

```json
{
  "providerId": "openai",
  "profileId": "default"
}
```

A resposta usa o mesmo contrato de status. Se o provider nao suportar refresh, o middleware retorna `ERR_LLM_REFRESH_UNSUPPORTED`.

## Inferencia

```http
POST /v1/projects/{projectId}/llm/responses
```

Request:

```json
{
  "providerId": "openai",
  "profileId": "default",
  "model": "gpt-5.6-sol",
  "instructions": "Responda de forma objetiva.",
  "input": [
    { "role": "user", "content": "Responda apenas: ok" }
  ],
  "stream": true,
  "store": false,
  "intelligence": "thinking",
  "serviceTier": "priority",
  "reasoning": {
    "effort": "medium",
    "summary": "auto"
  },
  "outputContract": {
    "id": "pockettrace.AIValidatedEnrichment.v1",
    "schemaHash": "sha256:43d728077867a5329320fcfff2f07b4426097d99fb7b6c6adde5178f71ec1060",
    "strict": true,
    "jsonSchema": {
      "$schema": "https://json-schema.org/draft/2020-12/schema",
      "type": "object",
      "properties": {
        "summary": { "type": "string" }
      },
      "required": ["summary"],
      "additionalProperties": false
    }
  }
}
```

`providerId`, `profileId`, `model` e `input` sao obrigatorios. `instructions`, `stream`, `store`, `intelligence`, `reasoning`, `serviceTier`, `max_output_tokens`, `outputContract` e `tools` sao opcionais e so devem ser enviados quando a capability correspondente permitir. O middleware converte `serviceTier` para o campo provider-specific `service_tier`. `max_output_tokens` e um limite portatil: o adapter o encaminha somente quando o wire do provider oferece esse controle; no endpoint Codex autenticado ele e consumido e omitido porque o upstream nao aceita esse parametro. O model e uma string livre para nao bloquear novos modelos. Campos adicionais podem ser enviados pelo HTTP no top-level e pelo MCP dentro de `extra`; adapters ignoram ou encaminham esses campos conforme sua implementacao.

### Output contract portavel

Quando presente, `outputContract` exige os quatro campos abaixo:

| Campo | Contrato |
| --- | --- |
| `id` | 1 a 128 bytes; comeca por alfanumerico e aceita apenas `A-Z`, `a-z`, `0-9`, `.`, `_` e `-`. Identifica nome e versao governados pelo consumidor. |
| `schemaHash` | SHA-256 do `jsonSchema` canonico (objeto reserializado em JSON compacto com chaves ordenadas), no formato `sha256:` + 64 hexadecimais minusculos. Nao e enviado ao provider. |
| `strict` | Precisa ser `true`. |
| `jsonSchema` | Objeto JSON com no maximo 64 KiB, profundidade 16 e ate 256 propriedades somadas em todos os keywords `properties`. |

O middleware valida somente o envelope e esses limites de seguranca. Ele
recalcula `schemaHash` sobre a forma canonica e rejeita divergencia antes do
provider; nao decide a semantica do schema e nao valida o
`outputText` contra o schema. O PocketKernel governa prompt, versao/hash e
validacao estrutural; o PocketTrace define e valida seu schema de dominio. O
middleware mantem credenciais e faz apenas a traducao de transporte:

- Codex/OpenAI Responses: `text.format={type:"json_schema",name,strict,schema}`;
- LM Studio Chat Completions: `response_format={type:"json_schema",json_schema:{name,strict,schema}}`.
- Claude Messages API: `output_config.format={type:"json_schema",schema}`;
- OpenRouter Chat Completions: `response_format={type:"json_schema",json_schema:{name,strict,schema}}`.

O nome provider-specific e derivado de `id` e recebe um sufixo do hash quando
precisa ser normalizado ou truncado. `schemaHash` e `outputContract` nunca sao
repassados como campos extras. O `jsonSchema` publico e o `schemaHash` nao sao
mutados. Na copia de transporte, os adapters removem apenas o keyword raiz
`$schema`, que identifica o dialect mas nao faz parte do subset Structured
Outputs. `$defs`, `$ref`, `anyOf` com `null`, `const`, `minLength`, `maxLength`,
`minItems` e `maxItems` sao preservados no wire. O schema bruto e mensagens do
provider que possam repeti-lo nao entram em logs.

Quando `outputContract` esta presente, um HTTP 200 so e devolvido se
`outputText` contiver exclusivamente um objeto JSON valido. Espacos externos
sao removidos; prose, Markdown fence, array, primitivo e resposta vazia viram
`ERR_LLM_OUTPUT_CONTRACT_UNSUPPORTED` (422). Essa verificacao e apenas sintatica:
`outputText` continua sendo string no envelope normalizado e o PocketKernel a
decodifica como objeto antes de validar contra `jsonSchema`. Se o
transporte ou modelo recusar structured output, o mesmo codigo 422 e usado. O
request antigo, sem `outputContract`, continua inalterado.

Resposta normalizada:

```json
{
  "events": [
    {
      "type": "response.output_text.delta",
      "payload": "{\"type\":\"response.output_text.delta\",\"delta\":\"{\\\"summary\\\":\\\"ok\\\"}\"}"
    },
    { "type": "done" }
  ],
  "responseId": "resp_123",
  "usage": {
    "inputTokens": 10,
    "outputTokens": 1,
    "totalTokens": 11
  },
  "outputText": "{\"summary\":\"ok\"}"
}
```

O consumidor deve preferir `outputText`. `events` existe para progresso/compatibilidade e `usage` e opcional.

## Erros

Formato unico:

```json
{
  "error": {
    "code": "ERR_LLM_AUTH_REQUIRED",
    "message": "autenticacao do provider necessaria"
  }
}
```

Codigos publicos:

| Codigo | HTTP esperado | Tratamento do consumidor |
| --- | ---: | --- |
| `ERR_LLM_PROVIDER_UNKNOWN` | 400 | Recarregar catalogo ou impedir selecao invalida. |
| `ERR_LLM_AUTH_REQUIRED` | 401 | Iniciar login/configuracao. |
| `ERR_LLM_AUTH_EXPIRED` | 401 | Reautenticar. |
| `ERR_LLM_REFRESH_UNSUPPORTED` | 400 | Ocultar refresh; o catalogo deve publicar `refresh=false`. |
| `ERR_LLM_REQUEST_INVALID` | 400/413 | Corrigir ou limitar payload. |
| `ERR_LLM_OUTPUT_CONTRACT_UNSUPPORTED` | 422 | Trocar modelo/provider ou executar fallback sem structured output conforme a politica do consumidor. |
| `ERR_LLM_PROVIDER_UNAVAILABLE` | 408/502/504 | Acionar fallback local do consumidor. `408` indica cancelamento, `504` timeout e `502` indisponibilidade/falha 5xx do provider. |
| `ERR_LLM_RATE_LIMITED` | 429 | Aplicar retry/backoff no consumidor. |
| `ERR_LLM_RESPONSE_EMPTY` | 502 | Tratar como falha transitoria/fallback. |
| `ERR_LLM_INTERNAL` | 500 | Tratar como falha transitoria/fallback. |

`error.details` e opcional e serve apenas para validacao de campos. No MCP,
`providerId`, `projectId` e `profileId` podem aparecer dentro de `error` como
contexto adicional; o cliente continua tomando decisao somente por `code`.

A aplicacao deve tratar codigo, nao texto. Ausencia do middleware, timeout e `ERR_LLM_PROVIDER_UNAVAILABLE` devem acionar o fallback proprio do consumidor, sem bloquear seu fluxo principal.

## MCP

As tools genericas espelham o contrato HTTP:

```text
llm_providers
llm_login_start
llm_login_status
llm_status
llm_refresh
llm_responses
```

No MCP, `projectId` vai nos argumentos da tool. No HTTP, ele vai no path. Novos consumidores devem usar apenas `llm_*`. As tools e rotas `openai_*`, `codex_responses`, `/auth/openai`, `/codex`, `/auth/lmstudio` e `/lmstudio` sao legadas e ficam restritas a compatibilidade.

`llm_providers` tambem recebe `projectId`; a tool consulta o endpoint HTTP
canonico em vez de manter um catalogo duplicado. Em todas as tools, o resultado
fica em `result.content[0].text` como JSON do mesmo contrato HTTP. Os argumentos
completos das seis tools estao no fixture
[`examples/llm-http-payloads.json`](./examples/llm-http-payloads.json).

## Politica de compatibilidade e depreciacao

As rotas `/v1/projects/{projectId}/llm/*`, as tools `llm_*` e o
`contractVersion` publicado pelo catalogo sao a API canonica. Novos consumidores
nao podem usar rotas ou tools provider-specific.

As rotas `/auth/openai/*`, `/codex/responses`, `/auth/lmstudio/*` e
`/lmstudio/responses`, junto das tools `openai_*` e `codex_responses`, sao
legadas. Elas recebem apenas correcoes de seguranca e compatibilidade, nao novas
features. Uma remocao exige nova versao major, aviso no changelog e ao menos uma
release de transicao. Nao existe data de remocao definida no v1.

Consumidores apenas referenciam este contrato; nao copiam logica de provider.
O build, os testes e o runtime do middleware usam somente arquivos e
dependencias deste repositorio. Da mesma forma, a indisponibilidade do
middleware deve degradar apenas a integracao opcional, nunca impedir que o
consumidor inicie ou execute suas funcoes locais.
