import type { Context } from '@deepseek-ai/cordis'
import type {
  ToolExecutionInput,
  ToolExecutionResult,
  ToolRunContext,
} from '@deepseek-ai/dsh-tools'
import { ToolExecutionPipeline } from '@deepseek-ai/dsh-tools/pipeline'

/**
 * A source lookup is a child of the active call. A new model batch would
 * allocate a new root and lose the parent's approval and host context.
 */
export async function dispatchSourceTool(
  ctx: Context,
  input: Pick<ToolExecutionInput, 'callId' | 'name' | 'arguments' | 'signal'>,
  owner: ToolRunContext,
): Promise<ToolExecutionResult> {
  const pipeline = new ToolExecutionPipeline(ctx, {
    get(name, scope, step) {
      const entry = ctx.tools.get(name, scope)
      return entry && (!step || step.declares(entry)) ? entry : undefined
    },
  })
  const prepared = await pipeline.prepare({
    ...input,
    rootCallId: owner.rootCallId,
    parent: { token: owner.token, host: owner.host },
    agent: owner.agent,
    toolStep: owner.toolStep,
  })
  const outcome = prepared.kind === 'dispatch' ? await pipeline.dispatch(prepared.exec) : prepared
  const result = await pipeline.complete(prepared.exec, outcome)
  if (result.concludesTurn) owner.concludeTurn()
  return result
}
