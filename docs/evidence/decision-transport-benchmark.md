# Benchmark local dos transportes de avaliação

Medição em um Mac M4 com conexões aquecidas e provedor simulado. Os valores são a mediana dos p95 de cinco execuções de 2.500 avaliações por cenário.

| Transporte | p95 com 1 avaliação | p95 com 8 avaliações | Redução com 8 |
| --- | ---: | ---: | ---: |
| HTTP sobre TCP | 82,25 µs | 396,20 µs | Referência |
| HTTP sobre socket Unix | 72,12 µs | 340,90 µs | 14,0% |
| HTTPS sobre TCP | 84,25 µs | 337,10 µs | Referência TLS |
| WebSocket seguro em loopback | 72,08 µs | 325,60 µs | 3,4% |

Ambos ficaram dentro da tolerância com uma avaliação por vez. O socket Unix chegou a 18,8% de redução numa rodada anterior e ficou abaixo da meta de 15% na rodada final. Os dois transportes estão disponíveis para testes por configuração explícita. A validação entre máquinas na LAN e a medição de ponta a ponta com a OpenAI estão pendentes.

```sh
go test ./internal/httpapi -run '^$' -bench '^BenchmarkDecisionTransport$' -benchtime=2500x -count=5
```

[Especificação de transportes](../DECISION_TRANSPORT_SPEC.md)

## Rodada de revisão

A mediana dos p95 em cinco execuções de 2.500 avaliações por cenário, no mesmo Mac M4 e com fallback desabilitado no benchmark dos novos transportes.

| Transporte | p95 com 1 avaliação | p95 com 8 avaliações | Redução com 8 |
| --- | ---: | ---: | ---: |
| HTTP sobre TCP | 190,3 µs | 582,5 µs | Referência |
| HTTP sobre socket Unix | 184,9 µs | 479,6 µs | 17,7% |
| HTTPS sobre TCP | 192,3 µs | 491,1 µs | Referência TLS |
| WebSocket seguro em loopback | 186,1 µs | 460,7 µs | 6,2% |

O socket Unix atingiu a meta nesta rodada e variou nas rodadas anteriores. A comparação WSS na LAN segue pendente. O teste de capacidade validou as 8 vagas por sessão WebSocket e as 32 vagas compartilhadas entre TCP, Unix e WebSocket. A especificação inclui o procedimento da medição na LAN com provedor simulado e do smoke de ponta a ponta com a OpenAI.
