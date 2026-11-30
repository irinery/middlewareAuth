# Transportes para avaliações de decisão

## Escopo e configuração

O socket Unix e o WebSocket atendem apenas a avaliações. Catálogo, login e status usam as rotas HTTP atuais. O cliente escolhe explicitamente o caminho do socket Unix na mesma máquina ou a URL `wss://` entre máquinas. HTTP sobre TCP é o padrão e serve de fallback para falhas de disponibilidade comprovadas antes do envio. Depois de um envio com resultado desconhecido, o cliente devolve erro de resultado indeterminado. Erros de autenticação e certificado são retornados direto.

O SDK Go é o cliente de referência do contrato. O PocketKernel pode consumir a API e continua responsável pelas regras de fluxo que usam as respostas das avaliações.

[Escopo dos transportes](adr/0001-escopo-dos-transportes-de-decisao.md) · [Seleção e fallback](adr/0002-selecao-do-transporte-de-avaliacao.md)

## Contrato

Sobre socket Unix, o cliente envia `POST /v1/projects/{projectId}/decisions/evaluate` com o corpo e a autenticação HTTP atuais.

O WebSocket usa `GET /v1/projects/{projectId}/decisions/ws` e negocia o subprotocolo `middlewareauth.decisions.ws.v1`. O projeto da conexão vem da URL. O cliente autentica a abertura com `Authorization: Bearer <MIDDLEWARE_CLIENT_TOKEN>`. Sessões com token rotacionado perdem acesso a novas avaliações.

Cada mensagem JSON tem `type` e `requestId`. O cliente envia `evaluate` com o corpo atual de avaliação em `payload`, ou `cancel` com o ID da avaliação a cancelar. O servidor devolve `result` com a resposta em `result`, ou `error` com os campos do erro HTTP em `error`. O `requestId` identifica uma avaliação em andamento na conexão e acompanha sua resposta, que pode chegar fora de ordem.

Os transportes compartilham o contrato de avaliação, as validações, o isolamento das credenciais por provedor, projeto e perfil e os limites de payload da operação HTTP.

[Contrato de decisões](DECISION_PROVIDER_CONTRACT.md) · [Rotação do token](adr/0003-autenticacao-dos-transportes-de-decisao.md) · [Concorrência no WebSocket](adr/0004-avaliacoes-concorrentes-no-websocket.md)

## Critério de desempenho

A métrica principal é o p95 da latência entre o envio de uma avaliação pelo cliente e o recebimento da resposta completa pelo mesmo cliente. O benchmark compara o HTTP atual sobre TCP, HTTP sobre socket Unix e WebSocket, com as conexões já abertas.

Use o mesmo payload, a mesma resposta e um provedor simulado para comparar os transportes. Meça cada topologia separadamente, com HTTP sobre TCP como referência na mesma máquina e na LAN.

A medição de ponta a ponta usa a OpenAI Decisions API e é reportada separadamente. Ela inclui a comunicação com o provedor e o tempo do modelo.

Para liberar cada transporte, o p95 com 8 avaliações simultâneas deve cair pelo menos 15% em relação ao HTTP sobre TCP com conexões já abertas na mesma topologia. Com uma avaliação por vez, a regressão máxima permitida é de 5% ou 0,1 ms, o que for maior. A medição real com a OpenAI continua no relatório de ponta a ponta.

## Controle de concorrência

Os valores iniciais configuráveis são 8 avaliações simultâneas por conexão WebSocket e 32 por processo do middleware. HTTP sobre TCP, HTTP sobre socket Unix e WebSocket compartilham as 32 vagas do processo. O benchmark deve validar esses valores.

A avaliação ocupa uma vaga depois da autenticação e da validação. O middleware libera a vaga assim que a execução local termina, inclusive em caso de erro ou cancelamento.

Quando um limite é atingido, o middleware devolve imediatamente `ERR_DECISION_CAPACITY_EXHAUSTED`, equivalente a HTTP `429`. A resposta WebSocket inclui o `requestId` da avaliação. A admissão funciona sem fila de espera. O cliente entrega esse erro ao chamador, sem retry automático ou fallback.

## Prazo e cancelamento

Cada avaliação tem seu próprio prazo. No WebSocket, o cliente pode pedir o cancelamento de uma avaliação pelo `requestId`. O middleware cancela todas as avaliações ainda em andamento quando a conexão fecha.

O middleware propaga o cancelamento ao pedido feito ao provedor e libera a vaga quando a execução local termina. O pedido pode já ter sido recebido pelo provedor quando o cancelamento chegar.

## Configuração e uso

| Configuração do servidor | Valor inicial e efeito |
| --- | --- |
| `DECISIONS_UNIX_SOCKET` | Vazio. Informe um caminho absoluto e curto em um diretório privado (`0700`) do usuário do processo. O socket é criado com modo `0600`. |
| `DECISIONS_WEBSOCKET_ENABLED` | `false`. Habilita a rota WebSocket de avaliação. |
| `DECISIONS_TRUST_LOOPBACK_PROXY` | `false`. Ative quando o proxy TLS estiver na mesma máquina e encaminhar o upgrade por loopback. O proxy precisa sobrescrever `X-Forwarded-Proto` com `https`. |
| `DECISIONS_MAX_IN_FLIGHT_PER_CONNECTION` | `8` avaliações por conexão WebSocket. |
| `DECISIONS_MAX_IN_FLIGHT` | `32` avaliações por processo. |

O listener TCP padrão é HTTP. Para servir `wss://` na LAN com esse listener, termine o TLS em um proxy de loopback. Um caminho de socket ocupado é preservado e o servidor HTTP continua disponível.

No Go SDK, `BaseURL` continua sendo o endpoint HTTP(S) para configuração e fallback. Preencha `DecisionUnixSocket` com o caminho local ou `DecisionWebSocketURL` com a URL base `wss://` do middleware. O SDK acrescenta a rota com o ID do projeto e reaproveita uma conexão por projeto. Para WebSocket, o fallback usa HTTPS ou HTTP em loopback. Use `Decisions.CloseConnections()` no encerramento do cliente.

### Mensagens WebSocket

Um pedido de avaliação pode incluir `timeoutMs` com o prazo restante em milissegundos. O servidor limita esse prazo ao seu timeout de provedor. `cancel` referencia o ID da avaliação e não gera uma resposta separada. O servidor pode responder à avaliação com erro de cancelamento. O campo `status` das mensagens `error` traz o status HTTP equivalente.

```json
{"type":"evaluate","requestId":"1","timeoutMs":1200,"payload":{"providerId":"openai-decisions","state":"Pedido entregue","questions":{"delivered":{"type":"noul","instructions":"O pedido foi entregue?"}}}}
```

```json
{"type":"error","requestId":"1","status":429,"error":{"code":"ERR_DECISION_CAPACITY_EXHAUSTED","message":"capacidade de avaliacoes ocupada"}}
```

### Benchmark local

```sh
go test ./internal/httpapi -run '^$' -bench '^BenchmarkDecisionTransport$' -benchtime=1000x -count=5
```

Compare `HTTP_Unix` com `HTTP_TCP` e `WSS` com `HTTPS_TCP`. O benchmark roda na mesma máquina. A validação LAN precisa repetir a comparação HTTPS/WSS entre duas máquinas representativas da implantação.

### Benchmark entre duas máquinas

No servidor da LAN, configure um proxy HTTPS com certificado confiável. Encaminhe as rotas de avaliação e a rota de identificação da fixture ao listener HTTP local, preserve o upgrade e sobrescreva `X-Forwarded-Proto` com `https`. Use um token exclusivo de benchmark de pelo menos 32 caracteres, disponibilizado como `DECISIONS_BENCH_TOKEN` nas duas máquinas.

```sh
DECISIONS_BENCH_LISTEN=127.0.0.1:18789 \
  go test ./internal/httpapi -run '^TestServeDecisionLANFixture$' -count=1 -v
```

A fixture serve `/__decision_benchmark_fixture`, `/v1/projects/acme/decisions/evaluate` e `/v1/projects/acme/decisions/ws`. Ela termina após 15 minutos e responde por um provedor simulado. No cliente da LAN, a verificação inicial exige que o endpoint confirme ser essa fixture. O benchmark de WSS falha se o transporte principal ficar indisponível, para evitar amostras HTTP por fallback.

```sh
DECISIONS_BENCH_HTTPS_URL=https://middleware-bench.example \
  go test ./internal/httpapi -run '^$' -bench '^BenchmarkDecisionLAN$' -benchtime=2500x -count=5
```

### Smoke com a OpenAI

O teste opt-in usa estado temporário, configura o provider com `OPENAI_API_KEY` e executa uma avaliação real. Ele registra a latência de ponta a ponta de uma chamada. A medição é independente do p95 do transporte.

```sh
DECISIONS_LIVE_OPENAI=1 go test ./internal/httpapi -run '^TestDecisionOpenAILive$' -count=1 -v
```
