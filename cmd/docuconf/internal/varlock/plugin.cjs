// The Varlock plugin docuconf varlock export loads for one run, from a
// temporary directory: it writes what a .env.schema declares as JSON
// (Facts in facts.go). It resolves no value and runs no resolver, and it
// never writes the value of a sensitive item.
//
// `varlock load --format json-full` has the values but not the types, and
// the documented generator input (ctx.fields) has the types but not their
// options, so this reads the options from ctx.graph. That is not a stable
// Varlock API: testdata/varlock pins the version the tests run against.
const { plugin } = require('varlock/plugin-lib');

plugin.name = 'docuconf';

const isStatic = (r) => r?.fnName === '\0static';

// A value: {value} when it is written in the schema, {fn, args} when a
// function computes it, or undefined when nothing sets it.
function node(r) {
  if (!r) return undefined;
  if (isStatic(r)) {
    return r.staticValue === undefined || r.staticValue === '' ? undefined : { value: r.staticValue };
  }
  if (r.fnName === '\0arrayLiteral' && r.isStatic) {
    return { value: (r.arrArgs ?? []).map((a) => node(a)?.value ?? '') };
  }
  if (r.fnName === '\0objectLiteral' && r.isStatic) {
    return { value: Object.fromEntries(Object.entries(r.objArgs ?? {}).map(([k, a]) => [k, node(a)?.value ?? ''])) };
  }
  // Only the arguments of the conditions the contract can hold are needed;
  // any other call's may hold anything, so they stay in the schema.
  const args = ['eq', 'ref', 'forEnv'].includes(r.fnName) ? (r.arrArgs ?? []).map((a) => node(a) ?? {}) : undefined;
  return { fn: r.fnName.replace('\0', ''), args };
}

function setting(v) {
  if (v instanceof RegExp) return { regex: v.source, flags: v.flags };
  if (Array.isArray(v)) return v.map(setting);
  if (v && typeof v === 'object') {
    if (Array.isArray(v.usageArgs)) return type(v);
    return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, setting(x)]));
  }
  return v;
}

function type(t) {
  return { name: t?.name ?? 'string', args: (t?.usageArgs ?? []).filter((a) => a !== undefined).map(setting) };
}

// varlock codegen generates code for an item whose @type it does not know,
// as if it were a string; varlock run refuses to start. An export must too.
function problems(item) {
  const errors = [item._schemaErrors, item.resolverSchemaErrors, item.decoratorSchemaErrors].flatMap((e) => e ?? []);
  return [...new Set(errors.filter((e) => !e.isWarning).map((e) => e.message))];
}

plugin.registerCodeGenerator({
  decoratorName: 'generateDocuconfFacts',
  generate: (ctx) => {
    const items = ctx.fields.map((f) => {
      const item = ctx.graph.configSchema[f.key];
      if (!item || !Array.isArray(item.defsForTypeGeneration)) {
        throw new Error('this version of Varlock is not supported by docuconf varlock export');
      }
      const required = item.getDec('required') ?? item.getDec('optional');
      const condition = required && !isStatic(required.decValueResolver) ? required : undefined;
      const def = item.defsForTypeGeneration.find((d) => d.itemDef.resolver);
      const value = node(def?.itemDef.resolver);
      const example = item.getDec('example')?.parsedDecorator.simplifiedValue;
      return {
        key: f.key,
        description: f.docs.description ?? '',
        type: type(item.dataType),
        dynamicType: (item._typeSpecPlan?.deferred?.length ?? 0) > 0,
        required: f.isRequired,
        requiredIf: condition && (condition.name === 'optional' ? { fn: 'optional' } : node(condition.decValueResolver)),
        sensitive: f.isSensitive,
        value: f.isSensitive && value && 'value' in value ? { hidden: true } : value,
        example: f.isSensitive || example === undefined ? undefined : String(example),
        deprecated: f.docs.isDeprecated,
        deprecation: f.docs.deprecationMessage,
        links: f.docs.docsLinks,
        problems: problems(item),
      };
    });
    return `${JSON.stringify({ currentEnv: ctx.graph.rootDataSource?.envFlagKey ?? ctx.graph.envFlagKey, items }, null, 2)}\n`;
  },
});
