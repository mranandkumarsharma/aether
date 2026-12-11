-- A workflow step can run one tool without a model. Its call is kept on the
-- execution; both are empty for an ordinary execution.
ALTER TABLE executions ADD COLUMN script_tool TEXT NOT NULL DEFAULT '';
ALTER TABLE executions ADD COLUMN script_arguments TEXT NOT NULL DEFAULT '';
