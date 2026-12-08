import type { NodeExecutor } from './node.types';

export class NodeRegistry {
  private readonly executors = new Map<string, NodeExecutor<any>>();

  register(...executors: NodeExecutor<any>[]): this {
    for (const e of executors) {
      if (this.executors.has(e.kind)) throw new Error(`IVR node "${e.kind}" is already registered`);
      this.executors.set(e.kind, e);
    }
    return this;
  }

  get(kind: string): NodeExecutor<any> | undefined {
    return this.executors.get(kind);
  }

  kinds(): string[] {
    return [...this.executors.keys()];
  }
}
