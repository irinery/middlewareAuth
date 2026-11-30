# Contrato canonico de provedores de decisao

Versao do contrato: `middlewareauth.decisions.v1`.

A API de decisões recebe um `state` e um mapa de perguntas (`noul`, `choice`
ou `score`) e retorna respostas tipadas com probabilidades. O catálogo e as
rotas de decisões são separados das rotas de chat LLM.

Todas as rotas exigem `Authorization: Bearer <MIDDLEWARE_CLIENT_TOKEN>` e
operam credenciais isoladas por `providerId + projectId + profileId`.

## Providers

```http
GET /v1/projects/{projectId}/decisions/providers?profileId=default
```

Retorna `contractVersion: middlewareauth.decisions.v1` e os providers
`typesafe-jev` (modelo default `jev-latest`) e `openrouter-jev` (modelo default
`~typesafe/jev-latest`) e `openai-decisions` (modelo default `gpt-6-luna`).
O catálogo deliberadamente não faz parte de
`llm/providers`.

## Configurar API key e consultar status

```http
POST /v1/projects/{projectId}/decisions/login
Content-Type: application/json
```

```json
{"providerId":"typesafe-jev","profileId":"default","apiKey":"<secret>"}
```

Para OpenRouter, use `providerId: "openrouter-jev"` e uma chave OpenRouter.
O middleware valida a chave com `GET /v1/models` na TypeSafe ou `GET /api/v1/key`
no OpenRouter. Para `openai-decisions`, use uma chave da plataforma OpenAI com
permissão para listar modelos e chamar Decisions. O login valida a chave com
`GET https://api.openai.com/v1/models`. A permissão para Decisions é exercitada
em `evaluate`. Em todos os casos o middleware salva a chave criptografada.
Consulte o status da credencial salva:

```http
GET /v1/projects/{projectId}/decisions/status?providerId=typesafe-jev&profileId=default
```

## Executar decisão

```http
POST /v1/projects/{projectId}/decisions/evaluate
Content-Type: application/json
```

```json
{
  "providerId":"typesafe-jev",
  "profileId":"default",
  "state":{"ticket":"Cobrado duas vezes; solicito estorno."},
  "questions":{
    "refund":{"type":"noul","instructions":"A pessoa pede reembolso?"},
    "route":{"type":"choice","instructions":"Qual área deve atender?","criteria":{"billing":"Cobrança e pagamentos","support":"Outros assuntos"}},
    "urgency":{"type":"score","instructions":"Qual a urgência?","criteria":["baixa","média","alta"]}
  }
}
```

`model` é opcional e usa o default do provider. Resposta:

```json
{
  "providerId":"typesafe-jev",
  "projectId":"acme",
  "profileId":"default",
  "model":"jev-latest",
  "answers":{
    "refund":{"type":"noul","noul":0.98},
    "route":{"type":"choice","choice":"billing","probabilities":{"billing":0.96,"support":0.04},"confidence":0.96}
  },
  "usage":{"input_tokens":120,"output_tokens":12}
}
```

Os adapters Jev preservam `answers` e `usage` como recebidos.
TypeSafe usa `POST https://api.typesafe.ai/v1/systemone`; OpenRouter usa
`POST https://openrouter.ai/api/alpha/decisions`. Os dois aceitam o mesmo corpo
de decisão, com IDs de modelo próprios de cada catálogo.

O provider `openrouter-jev` é intencionalmente distinto de `openrouter`:
`openrouter` é chat no contrato `middlewareauth.llm.v1`; `openrouter-jev` é
decisão e nunca aparece na lista de chatbots.

## OpenAI Decisions

Para comparar com o Jev, repita o exemplo de avaliação com
`"providerId":"openai-decisions"` e sem o campo `model`. O adapter usa
`POST https://api.openai.com/v1/decisions` com `gpt-6-luna`. O `state` textual
segue como `input`. Para outros valores JSON, o adapter envia o JSON
serializado como texto. Esse contrato cobre avaliações a partir de texto e JSON.

| Pergunta no middleware | Tradução para OpenAI | Resposta normalizada |
| --- | --- | --- |
| `noul` | `predicate` | `noul` recebe a probabilidade de a condição ser verdadeira. |
| `choice` | `choices` recebe o mapa `criteria` convertido em 2 a 255 opções. | `choice`, `confidence` e `probabilities` por opção. |
| `score` | `levels` recebe os 2 a 10 rótulos distintos de `criteria`, na ordem informada. | `score`, `legend`, `confidence` e `probabilities` por rótulo. O índice do primeiro nível é 0. |

O adapter indexa `answers` pelo ID de cada pergunta e preserva `usage`.
Uma recusa vem como `{"type":"refusal"}` na pergunta correspondente.
A OpenAI pode responder as outras perguntas na mesma chamada.

[Guia da OpenAI](https://developers.openai.com/api/docs/guides/decisions) ·
[Referência de POST /v1/decisions](https://developers.openai.com/api/reference/resources/decisions/methods/create)

## MCP

O servidor MCP expõe `decision_providers`, `decision_login`, `decision_status`
e `decision_evaluate`, correspondentes às rotas acima. As ferramentas
`llm_providers` e `llm_responses` seguem exclusivas de modelos conversacionais.

## Transportes de avaliação

O contrato de `evaluate` também está disponível via HTTP sobre socket Unix e via
WebSocket seguro. A [especificação de transportes](DECISION_TRANSPORT_SPEC.md)
documenta os endpoints, a configuração do servidor e do SDK Go e o benchmark.
