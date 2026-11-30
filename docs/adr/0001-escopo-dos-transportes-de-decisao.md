# Restringir os novos transportes à avaliação de decisões

Socket Unix e WebSocket atendem à operação `decisions/evaluate`, que se repete a cada decisão. Catálogo de provedores, cadastro de credenciais e consulta de status continuam nas rotas HTTP atuais, preservando o fluxo de configuração dos clientes e mantendo o envio de chaves de provedor no fluxo de login existente.
