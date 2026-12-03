---
title: "The Overview Driver row names the driver the component runs (#2901)"
date: 2026-12-02
refs: [2901]
---

The component Overview's **What it is** card read its Driver row from the product, so a component
whose endpoint was attached with a different driver showed the product's suggestion and the
operator doubted the attach had worked. The row now lists the drivers the component's endpoints
were attached with, each once; while none is attached it shows the product's driver and says it is
only suggested.
