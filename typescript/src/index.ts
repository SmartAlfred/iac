import { Api } from "./api.js";
import { Tools } from "./tools.js";
import { AlfError, Transport, type AlfOptions, type RequestOptions } from "./transport.js";

export { AlfError, type AlfOptions, type RequestOptions };
export type * from "./types.js";
export type * as ToolInputs from "./tool-inputs.js";

/** What `wait_for_deployment` answers. More fields can appear at any time. */
export interface FinishedDeployment {
  id: string;
  status: string;
  done: boolean;
  /** The service's address, once live. */
  url?: string | null;
  log_tail: string;
  [field: string]: unknown;
}

/** A deployment that failed: `deployment.log_tail` has the end of its log. */
export class DeploymentFailedError extends AlfError {
  override name = "DeploymentFailedError";
  readonly deployment: FinishedDeployment;
  constructor(deployment: FinishedDeployment) {
    super(`Deployment ${deployment.id} failed\n${deployment.log_tail}`, { code: "deployment_failed", details: deployment });
    this.deployment = deployment;
  }
}

/**
 * Alf from code. Each endpoint of the REST API is a method (`alf.createService(…)`), with types;
 * each tool of the MCP server is one of `alf.tools` (`alf.tools.createService(…)`).
 */
export class Alf extends Api {
  readonly tools: Tools;

  constructor(options: AlfOptions = {}) {
    super(new Transport(options));
    this.tools = new Tools(this.transport);
  }

  /**
   * Waits until a deployment is live (or, for a candidate, ready to promote; or replaced by a newer
   * one: see `status`). Throws DeploymentFailedError when it fails, and an AlfError with code
   * `timeout` when it isn't done in time (default 15 minutes).
   */
  async waitForDeployment(deployment_id: string, { timeoutMs = 15 * 60_000, signal }: { timeoutMs?: number; signal?: AbortSignal } = {}): Promise<FinishedDeployment> {
    const end = Date.now() + timeoutMs;
    for (;;) {
      const left = Math.ceil((end - Date.now()) / 1000);
      if (left <= 0) throw new AlfError(`Deployment ${deployment_id} isn't done after ${timeoutMs / 1000} s`, { code: "timeout" });
      const d = await this.tools.waitForDeployment<FinishedDeployment>({ deployment_id, timeout_s: Math.min(left, 50) }, { signal });
      if (d.status === "failed") throw new DeploymentFailedError(d);
      if (d.done) return d;
    }
  }
}
