# Configurar o transporte de avaliação por ambiente

O cliente usa HTTP sobre socket Unix quando recebe um caminho de socket, WebSocket seguro quando recebe uma URL `wss://` e o endpoint HTTP existente como padrão. A configuração por ambiente permite escolher o transporte a partir do acesso real ao socket ou ao endereço de rede.

O cliente recorre ao endpoint HTTP(S) configurado somente quando o transporte primário está indisponível e é possível afirmar que a avaliação ainda não foi enviada. Se a conexão falhar com o envio já iniciado e o cliente não puder determinar o resultado, retorna um erro de resultado indeterminado. Assim, uma avaliação que o provedor talvez já tenha executado e cobrado não é repetida automaticamente. Falhas de autenticação ou certificado são retornadas direto.
