# Pós-processamento de ditado com o plano ChatGPT

A interface local em `/v1/compat/openai` revisa texto já transcrito. O Handy usa essa interface como provedor personalizado. O servidor traduz a chamada para a Responses API com a autorização do plano ChatGPT.

## Configuração do servidor

| Variável | Valor |
| --- | --- |
| `MIDDLEWARE_CHAT_CLIENT_TOKEN` | Token exclusivo dessa integração. Gere com `openssl rand -hex 32`. |
| `MIDDLEWARE_CHAT_OPENAI_MODEL` | Opcional. Modelo padrão quando a chamada omite `model`. O padrão é `gpt-6-luna`, sujeito à disponibilidade na conta conectada. |

A interface exige que o servidor escute em loopback IPv4. Use um token distinto do token que dá acesso às rotas de projeto. O token local autentica o Handy. O acesso à OpenAI usa **Sign in with ChatGPT**, com autorização de uso do plano feita no navegador. A sessão fica criptografada no armazenamento do middleware.

## Conectar o plano ChatGPT

Envie `POST /v1/compat/openai/authorize` com `Authorization: Bearer <MIDDLEWARE_CHAT_CLIENT_TOKEN>`. Abra o valor retornado em `authorizationUrl` no navegador e use **Continue with ChatGPT** para autorizar o uso do plano. O retorno passa por `GET /v1/auth/chatgpt/callback` no servidor local. A rota de autorização também serve para refazer o login da conta vinculada, quando necessário. A OpenAI disponibiliza os controles de uso e limites em [Settings → Usage](https://chatgpt.com/settings/usage).

## Contrato HTTP

Envie `Authorization: Bearer <MIDDLEWARE_CHAT_CLIENT_TOKEN>` nas duas rotas usadas pelo cliente:

- `GET /v1/compat/openai/models` retorna uma lista OpenAI. A lista contém os modelos visíveis para a conta conectada. Cada entrada publica o ID exato em `id` e o nome em `display_name`. O catálogo bem sucedido é reutilizado por até cinco minutos dentro da mesma sessão.
- `POST /v1/compat/openai/chat/completions` recebe `model`, `messages` com `role` e `content` textual, `stream` omitido ou `false` e `reasoning_effort` omitido ou `"none"`. Exige uma mensagem `user`. Selecione um ID do catálogo. Nomes exibidos também são aceitos quando resolvem para um único ID. A resposta inclui `choices[].message.content` e `choices[].finish_reason`.

O corpo segue o limite HTTP existente. O middleware agrega a resposta de texto do upstream e só retorna sucesso após o evento de conclusão. Erros trazem `error.code`, `error.type` e `error.message`. Antes do consentimento ou se a conexão precisar ser refeita, o catálogo e a inferência retornam `401 chatgpt_login_required`. O middleware renova a sessão automaticamente enquanto o refresh token for válido. Se a OpenAI recusar o refresh token, refaça a conexão pela rota de autorização. Restrições do plano e falhas temporárias são retornadas separadamente.

## Configuração no Handy

Em **Settings → Post Processing**, ative o pós-processamento e selecione **Custom**. Em **API Format**, escolha **OpenAI**.

| Campo | Valor |
| --- | --- |
| Base URL | `http://127.0.0.1:18787/v1/compat/openai` |
| API Key | Valor de `MIDDLEWARE_CHAT_CLIENT_TOKEN` |
| Model | Modelo anunciado por `/models` |

Use o atalho **Transcribe with Post-Processing** pra ditar e revisar o texto. A URL acima pressupõe que o middleware roda no mesmo Mac, na porta padrão.
