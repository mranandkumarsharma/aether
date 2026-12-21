-- A chat keeps the model it started with. Chats from before had none of their
-- own and followed their agent: they keep the model of the agent version they
-- began with.
UPDATE sessions SET model = COALESCE((SELECT model FROM agents WHERE agents.id = sessions.agent_id), '')
WHERE chat = 1 AND model = '';
