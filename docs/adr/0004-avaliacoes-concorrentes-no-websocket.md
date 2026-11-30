# Correlacionar avaliações concorrentes no WebSocket

Uma conexão WebSocket pode carregar várias avaliações simultâneas. O cliente atribui um `requestId` a cada avaliação e o middleware devolve o mesmo identificador na resposta. Cada resposta pode sair assim que estiver pronta, inclusive antes de respostas a pedidos anteriores.
