# Aplicar a rotação do token às conexões de avaliação

Cada avaliação via HTTP sobre socket Unix usa o token vigente do middleware. O WebSocket autentica com esse mesmo token na abertura. Quando o token é rotacionado, sessões abertas com o token anterior perdem acesso a novas avaliações e o cliente precisa reconectar com o token vigente. A validade da sessão acompanha a validade da credencial usada na abertura.
