# Intent: price indexes that tools share

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-31 |
| **Status** | Draft, written at the owner's request while specifying OpenCAMA Land Painter. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Part of** | [`../assessment-workflow/intent.md`](../assessment-workflow/intent.md) |
| **Depends on** | [`../archive/modeling-datasets/spec.md`](../archive/modeling-datasets/spec.md), [`../archive/object-storage/spec.md`](../archive/object-storage/spec.md), [`../archive/batch-jobs/spec.md`](../archive/batch-jobs/spec.md) |
| **Lines up with** | The drafts for [input sets](https://github.com/civil-labs/civil-os/pull/251) and [modeling runs](https://github.com/civil-labs/civil-os/pull/252) |

## Problem

A sale from three years ago says what a property was worth then, not on the
valuation date. Before comparing values with sales, tools adjust each price for how
the market has moved since, using a **price index**: the price level in each
period, usually for one kind of property.

civil-os datasets hold the prices paid. A tool that adjusts them keeps the result
with its own output, as the datasets spec decided. That leaves gaps once an office
uses more than one tool:

- **The same sale can have two adjusted prices.** Model Runner and Land Painter
  both adjust prices. If their settings or sales differ, land values are judged
  against one price and market values against another, and both go on one roll.
- **The index isn't kept, only its effect.** The draft formats store each sale's
  adjusted price, but not the index behind it. In an appeal, the office must explain
  why a sale of 200,000 was counted as 230,000.
- **An office's own index has nowhere to go.** Some offices publish or approve one.
  Today it would be entered in each tool separately.
- **An index is easy to get wrong with few sales.** Model Runner found that indexes
  made from a few hundred sales or fewer can be off by 10% or more. One that has
  been reviewed is worth reusing.

## Proposed outcome

All in the real property assessment module.

1. **A price index set** is registered like the workflow's other objects: a tool
   uploads its files, and a job checks and records them. It never changes. A
   revision is a new set that names the old one.
2. **It holds one or more indexes.** Each has a name, a description of the sales it's
   for, and the price level in each period.
3. **It says where it came from:** the tool and version that made it and the dataset
   it used, or the office's own source. Each index says how many sales it was made
   from, when that's known.
4. **Any tool can apply it and get the same adjusted price.** The format says exactly
   how: how to read levels between periods, before the first and after the last, and
   how to round.
5. **Runs and input sets name the index set they used,** so a roll's evidence includes
   it.
6. **Anyone the policy allows can list and download them.**

## Affected users and systems

- **Modelers** make or choose an index once and use it in each tool.
- **Appeals staff** can show how a sale's price was adjusted.
- **Model Runner and OpenCAMA Land Painter** could each make a set or use one.
  Neither waits for this: until it exists, each makes its own adjustment.
- **The input sets and modeling runs formats** gain an optional reference to a set.

## Constraints

- **civil-os stores and checks indexes. It never calculates them,** as the workflow
  intent says of all tools' work.
- **Datasets keep the prices paid.** An adjusted price never replaces one.
- **No adjustment is a valid choice.** Nothing requires an index.
- **The format belongs to no tool.** openavmkit can already read an index from a file
  with a `period` and an `index` column, which is a useful starting point.
- **No repeated data across objects.** See the first question below.
- **Synthetic data only,** in fixtures, examples and docs.
- **Schema changes:** the owner generates the migrations.

## Success criteria

- Two tools given the same dataset and index set get the same adjusted price for every
  sale.
- From a run or input set that used one, a client can find the index set, the dataset
  it was made from, and the level applied to any sale.
- An office's own index, not made by a tool, can be registered and used.
- A set with a missing or negative level, overlapping periods or an unknown dataset is
  refused, with every reason given.
- Runs and input sets that name no index set stay valid.

## Open questions (carry into the spec)

- **Are adjusted prices still stored?** With an index named, each could be
  recalculated, so storing them repeats data. But a stored price can be checked, and
  shows what the tool really used.
- **How does a sale find its index?** By a rule on dataset fields, by a list of sales, or
  by the tool's choice, recorded in its run or set?
- **Which date are prices adjusted to?** A set could fix it, or give levels only and let
  each tool use its valuation date.
- **Is an index tied to one dataset?** An office's own index isn't made from one, and an
  index might be reused with a newer dataset.
- **Which kinds of adjustment?** Only price levels over time, or also ones that differ by
  neighborhood or price range?
- **Is there an approved index?** Should an office be able to mark the one that tools
  suggest first?
- **Order of work.** After input sets and runs can be registered, or before their formats
  reach 1.0?

## Out of scope

- Calculating an index in civil-os.
- Adjusting prices for anything but time, such as financing or personal property.
- Deciding which sales are valid.
