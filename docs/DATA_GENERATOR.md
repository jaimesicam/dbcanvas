# Data Generator

The **Data Generator** puts realistic test data into your deployed databases, three ways:

- **Existing table** — fill a table or collection that already exists. It reads the table's
  structure, picks a generator for each column, lets you adjust them, previews the result,
  test-inserts a few rows, and then inserts as many rows as you ask for — or until the table
  reaches a size, or at a rate until you stop it.
- **Several tables** — fill tables you already have in one job, parents first, with row counts
  that follow their foreign keys (SQL only).
- **Scenario** — create a whole related schema and fill it in one job: an online store, an HR
  application, a library, a blog, a helpdesk, or the small starter set. The rows follow the rules
  real data follows: totals add up, dates come in order, a few customers place most of the orders.

The same things can be done from the command line (`dbcanvas datagen`, [below](#command-line)).

Engines: **PostgreSQL**, **MySQL** (including PXC, MariaDB and MySQL Community) and **MongoDB**.
Open **Data Generator** from the rail's **Data tools** menu, or at `#data-generator`.

![The Data Generator with a table chosen and its column template ready](screenshots/data-generator.png)

Jobs of every kind are listed on the right, running and recent, with **Cancel**, **Run again**
(the same settings and seed) and **Copy as API call**. They are kept after a restart (the 200 newest); one that was running when DBCanvas
stopped shows as *interrupted*.

## Fill an existing table

1. **Connection** — pick a running database node from the list (type to narrow it by stack, node or
   engine). Connections come from your stacks; you never enter a host or password.
2. **Database & table** — pick a database, then a table (or collection). Each entry shows its row
   count (exact for a small table, `~` an estimate for a large one). A partitioned PostgreSQL
   table is listed once, by its parent; its partitions are not listed.
   A node with no database of its own, or a database with no tables, offers **Create a sample data
   set**: the [starter scenario](#scenarios) in `dbcanvas_sample` (customers and orders, filled).
   When `dbcanvas_sample` already exists it is opened as it is.
3. **Column template** (or **Field template** on MongoDB) — review the generator chosen for each
   column, change any of them, set options, or tick **skip**. **Reset** puts every column back to
   its inferred generator; **Skip nullable** skips every column that may be NULL.
4. **Generate** — set the options below, then **Preview** (10 or 50 sample rows, nothing written;
   **Copy as INSERT** copies them as a statement), **Test insert** (below), and **Generate**. The
   run bar (the summary line and these buttons) stays in view while a long template scrolls.

Progress shows rows inserted, rows/s, elapsed time, ETA and the failed rows, with the first five
distinct errors and the rows each cost. When it is done on MySQL or PostgreSQL, **View the rows in
Explorer** opens the table in the [Database Explorer](DATABASE_EXPLORER.md).

What a button brings about (the sample rows, the test's result, the job, an error) is scrolled into
view when it appears.

### Test insert

Before a job writes anything it inserts 20 generated rows inside a transaction and rolls them
back. When the table refuses them — a CHECK, a domain, a trigger, a value its type does not take —
the job stops there, nothing is written, and the message names the column when it can (from the
server's message, the offending value or the constraint's name). The **Test insert** button runs
the same check on its own and highlights the column. A MySQL table that is not InnoDB cannot roll
back, so its test is skipped and the job says so. (A rolled-back insert still advances an
auto-increment counter or a sequence.)

### Generate options

| Option | Meaning | Range | Default |
| --- | --- | --- | --- |
| **Run until** | *a row count*; *a size on disk* (the table and its indexes; on MongoDB the documents' size); or *stopped* — a trickle at the rate below until you press **Stop**. | | a row count |
| **Total rows** | Rows (or documents) to insert, with *a row count*. | 1 – 1,000,000,000 | 1000 |
| **Target size (MiB)** | With *a size on disk*. | 1 MiB – 16 TiB | 1024 |
| **Rows per second** | A cap on the insert rate, so a fill can run beside a benchmark; required for a trickle. | 0 (no cap) – 10,000,000 | 0 |
| **Empty the table first** | Truncates the table (deletes every document) before the fill, once you type its name. A table other tables reference cannot be truncated, and nothing is cascaded. | | off |
| **Write to** | *the table*, or a *SQL*, *CSV* or *NDJSON* file to download (**Download the file** on the finished job; `GET /api/datagen/jobs/{job}/file`). The table is read — its columns, and the rows its foreign keys may point to — but nothing is written to it. A value that is an SQL expression (a PostGIS call, an array) is written as SQL text in a CSV or NDJSON file, with a warning. Files are kept in `~/.dbcanvas/datagen-files`, one per job. With a row count only; PostgreSQL and MySQL. | | the table |
| **Bulk load** | From 50,000 rows (a row count, no rate limit) the rows go in with `COPY … FROM STDIN` on PostgreSQL and `LOAD DATA INFILE` on MySQL (from a file written into the server's `secure_file_priv` folder, then removed), 20,000 at a time — several times faster than INSERT. A batch whose values include an expression (a PostGIS call, an array, a column left to its DEFAULT) goes in with INSERT. MySQL with `secure_file_priv` NULL uses INSERT, with a warning. API `bulk`: `auto` (this), `on`, `off`. | | auto |
| **Then churn** | After the fill, rewrite a share of the table's rows with newly generated values and delete another share, to make dead tuples, fragmentation, purge lag and replication traffic on purpose. Updates touch the ordinary columns (not keys, unique columns, references or computed ones); rows are taken in primary-key order from random starting points, a thousand at a time. A delete that another table's rows refer to stops the deletes, with a warning. With **Total rows** 0 it only churns. Needs a primary key of one integer column; PostgreSQL and MySQL. | 0–100% each | 0 |
| **Batch size** | Rows per INSERT statement (a statement is also cut at 4 MiB). | 1 – 20,000 | 1000 |
| **Workers** | Parallel insert workers. | 1 – 16 | 4 |
| **FK sample** | How many rows to read from each referenced table (SQL only). | 1 – 100,000 | 500 |
| **Seed (0=random)** | Fixes the generated values so a run can be repeated. | | 0 |
| **On error: stop** | Stop the job at the first failed batch. Off: count the rows and continue. | | on |

A value outside its range is refused with a message, never replaced. The same holds for a
generator's options: a minimum above the maximum, a NULL share above 100, a constant that is not a
number for a numeric column, NULL for a NOT NULL column, a range the column's type cannot hold.

**Seeds.** A batch's values depend only on the seed and where the batch starts, so the same seed
gives the same rows whatever the number of workers (the insert order can differ). Dates are
generated relative to a "now": with a seed it is the start of today (UTC), so a seeded run repeats
all day; the API's `asOf` fixes it for good. Into a table that already has rows — **Run again**,
say — the starting row count is mixed into the seed, so the new rows do not repeat the earlier
run's unique values: the same seed and the same starting table give the same rows.

**Size.** A fill to a size inserts a first batch (about a twentieth of the target), measures how
much the table grew, and caps the rows where the target falls, measuring again as it goes. It lands
near the target, not on it: a small table's indexes grow in steps, and MySQL's sizes come from
InnoDB's statistics, which it refreshes (`ANALYZE TABLE`) at each reading.

**Statuses.** *done* — every row went in (a trickle you stopped, or a fill that reached its size, is
done too). *partial* — some rows went in and some failed. *error* — none went in, or the test insert
failed. *canceled* — stopped by you; rows already written stay.

### Column template (SQL)

Each row shows the column name, type, flags — **PK**, **UNIQUE**, **FK→table(columns)**,
**identity**, **generated**, **NOT NULL**, **DEFAULT**, **CHECK** (its expression on hover; amber
when the generator cannot read it), **partition key**, **unsupported type** — a **Generator** list
(the inferred one marked with a dot), its options, and **skip**. Warnings above the grid name what
will not work before you try: a NOT NULL column of a type no generator fills, a CHECK that cannot be
read, a NOT NULL reference to its own table.

**How a default generator is picked.** The column's type is decided first; a name only chooses
among generators of that type, so `link_count INT` gets an integer, never a URL.

1. Generated, identity and serial columns → **Use database default** (left out of the INSERT).
2. Foreign key → **Foreign key sampler**; a nullable reference to its own table → **Tree of this
   table** (below).
3. pgvector, or MySQL's `VECTOR(N)` → **Vector embedding**; enum → **Enum-like value** with the real labels; MySQL SET →
   **Set members**; TimescaleDB hypertable time column → **Time-series timestamp**.
4. A CHECK the generator can read: a list of values → **One of a list**; a pattern
   (`col ~ '^[0-9]{5}$'`, `REGEXP`) → **Pattern**; a range → the bounds of the number generators.
5. By type, then name: integers (unique ones **Sequential integer**, `age`, `year`, counts and
   ratings with small ranges), decimals (**Price**, **Latitude**/**Longitude**, **Percentage**,
   metrics), dates (**Date of birth**, **Date**), timestamps (`updated_at` → **After another
   column**, `created_at` → **Recent timestamp**), and text by name — names, email, username,
   phone, street, address, city, region/state, postal code, country, ISO country code, company,
   job title, URL, hostname, IP, MAC, UUID, ULID, SKU, EAN-13, ISBN, currency, gender, color,
   product, category, slug, token, hash, password hash, user agent, HTTP method and status, MIME
   type, title, and prose (**Sentence** or **Paragraph**) for descriptions and comments.

Within a row, a person (first name, last name, email, username, gender) and a location (city,
region, postal code, country, phone format, latitude and longitude) are consistent with each other,
from 314 first names, 297 last names and 77 cities in 42 countries.

**Options by generator**

| Generator | Options |
| --- | --- |
| Any, on a nullable column | **null%** — share of NULLs |
| Random integer, Random decimal, Price, Percentage, Age, Year, TimescaleDB metric | **min**, **max** |
| Normal distribution | **mean**, **sd**, **min**, **max** |
| Sequential integer | **start** (default: after the largest value already there) |
| Date, Timestamp, Recent timestamp | **from**, **to** — a date or an offset such as `-2y`, `-90d`, `now` |
| After another column | the column, **at most N days** later |
| Date of birth | **age** range |
| One of a list | **values** — `a, b, c` |
| Weighted list | **values** — `gold:1, silver:3, bronze:6` |
| Pattern, SKU | **pattern** — `[A-Z]{3}-[0-9]{5}`, `(EU|US)-\d{4}` |
| Array of values | **elements** min–max |
| Random boolean | **true%** |
| Random bytes, Token | **length** |
| Vector embedding | **dim** (the column's own dimension by default) |
| Device/sensor ID | **devices** |
| Constant value | the value |
| Computed from other columns | an **expression** over the row's other columns (below) |
| Copy of another column | the column |
| Foreign key | how rows spread over the parents (below) |
| Tree of this table | **roots %**, **levels**, **children** (below) |

**Computed columns.** **Computed from other columns** takes an expression in the language YAML
scenarios use: other columns by name, numbers, `+ - * /`, durations (`3d`, `2h`, `90m`), `now()`,
`normal(mean, sd)`, `uniform(a, b)`, `round(x, n)`, `min`, `max` and `oneof(…)` — `quantity *
price`, `created_at + normal(3d, 1d)`, `round(subtotal * 1.2, 2)`. One computed column may use
another; they are worked out in the order that needs, and a circle is refused. A column it uses
must be generated (not skipped or left to the database). The plan is tried on one row before the
job, so a mistake such as multiplying a time is said up front; a value that cannot be computed in
a row (an operand that is NULL, a division by zero) is NULL. **Copy of another column** takes the
other column's value. Churn rewrites a computed column only together with every column it uses.

### Saved templates

The bar above the column (or field) template keeps your choices. **Save** stores every column's
generator, options and skip, with the row count, batch and workers, under a name. A template belongs
to a table's *shape* — the engine and its columns' names and types, in order — and is offered for
every table of that shape, on any node: the same table on another server, or a copy in another
database. **Apply** puts it back; **Export YAML** downloads it, **Import YAML** adds one (from
another DBCanvas, or edited by hand). Templates are kept in DBCanvas's database, at most 500; saving
the same name for the same shape replaces the earlier one.

```yaml
apiVersion: dbcanvas/v1
kind: DataTemplate
name: recent hires
engine: mysql
signature: 3f1c0b6a9e2d4c71     # the table's shape, from the columns endpoint
table: dg_set.employees         # where it was saved from
rows: 5000
columns:
- {name: hired_at, generator: recent, options: {}, skip: false}
- …
```

### Keys and constraints

- **Unique text columns** get a per-run token (inside the column's length: the value is shortened
  to make room), so a run never repeats a value and two runs do not collide. A column of at most
  four characters (a CHAR(3) code) gets values the table does not hold yet, compared without case
  (`lon` is refused next to `LON` under MySQL's usual collations), and the job is refused when too
  few are left. A longer column too short for the token's prefix gets the row number alone,
  numbered on from the table's rows, with a warning; one too short even for that is refused.
  Non-text unique values (UUIDs, timestamps) are never altered.
- **Unique columns limited to a list** (an ENUM, or a CHECK such as `priority IN ('low', …)`) take
  the values the table does not hold yet, each once; when there are fewer than the rows asked for,
  the job is refused (and in [Several tables](#fill-several-tables) that table is skipped, with a
  warning, while the others are filled).
- **Unique integer columns** are sequential, starting after the largest value already there.
- **Multi-column unique keys** (a composite primary key included): an integer member becomes
  sequential; when the members are foreign keys, each row gets a different combination of parent
  rows, never one the table already holds (refused up front when there are fewer free
  combinations than rows); else a text member carries the token.
- **A unique foreign key** (a fine per loan, a profile per user, a primary key that is also a
  foreign key) takes parent rows that are not referenced yet, each once — as many as the rows asked
  for, whatever **FK sample** says — and is refused up front when fewer are free.
- **CHECK constraints and domains** are read: ranges, lists (`IN (…)`, `= ANY (ARRAY[…])`, and
  `= 'x'` or `= 'x' OR = 'y'`, the forms PostgreSQL and MySQL store short lists in) and patterns are
  honoured, and the test insert catches the rest.
- **Partitioned tables** (PostgreSQL range and list partitioning): the partition key takes values
  inside the partitions, one drawn at random per row.

### Foreign keys

A foreign-key column samples real rows from the table it references (up to **FK sample**, in an
order fixed by the seed) and picks among them. A **composite** foreign key takes all its columns
from the same parent row. If a NOT NULL foreign key references an empty table, the job is refused
before inserting; a nullable one gets NULL and a warning.

How the rows spread over the parents is a choice on the column:

| Spread | What it does |
| --- | --- |
| **evenly** (default) | each row picks one of the sampled parents |
| **long tail (zipf)** | a few parents take most rows (a few customers place most orders) |
| **exactly N per parent** | reads as many parents as the rows need, ⌈rows ÷ N⌉, and gives each N rows (three lines per order) |
| **min–max per parent** | reads every parent (up to 1,000,000) and gives each a count between the two, fixed by the seed; with fewer rows than the counts add up to, no parent goes over its count |

The last two need a row count (not **until size** or a trickle), and are refused up front when
the parents cannot take the rows. A unique foreign key takes each parent once, and a composite
one takes its parents evenly.

A nullable reference to the table itself (`manager_id → employees.id`) uses **Tree of this
table**: the rows are inserted, then linked — the first **roots %** (default 5) stay roots and every
later row points at an earlier one — so the hierarchy is real. **levels** limits its depth and
**children** how many rows point at one; once every level is full, a row starts a new root rather
than break either limit. A NOT NULL self-reference can only point at rows
that already exist.

### Field template (MongoDB)

DBCanvas samples up to 200 documents to infer each field's BSON type, including embedded documents
and arrays, and reads the collection's unique indexes. The template is fully editable at every
depth: **Add field**, **sub-field** on an embedded document, the element type and generator of an
array, rename, retype, remove.

- BSON types: ObjectId, String, Int32, Int64, Double, Decimal128, Boolean, Date, Timestamp, Binary,
  Regex, JavaScript, Embedded document, Array, MinKey, MaxKey.
- String fields offer the same generators as SQL text columns.
- Options apply at every level, nested fields included: **null%**, **skip**, **min**/**max**,
  **start**, **elements** for arrays, **bytes** for Binary, **values** for lists.
- A constant keeps the field's type: `42` is an Int32 in an Int32 field, `2026-01-31` a Date.
  One that does not parse is refused. An Int32 range past 2^31 is refused (use Int64); a sequential
  Int32 that runs past it becomes an Int64 rather than wrapping.
- `_id` is skipped by default so MongoDB assigns it. A sequential `_id` (or any sequential field
  with a unique index) continues after the largest value already there.
- Preview shows five documents as Extended JSON.
- **JSON Schema.** A collection with a `$jsonSchema` validator is described by it first: its
  properties in order, their BSON types, which are required (the rest may be left out or null),
  nested objects and array items, and options taken from the schema — an `enum` becomes a
  *one of* list, `pattern` a pattern, `minimum`/`maximum` a range, `minItems`/`maxItems` the
  array length. Fields the sample shows and the schema does not name follow. Such a field says
  *(from the collection's JSON Schema)*.
- **References.** *Reference (another collection)* takes each value from another collection of
  the same database — its `_id` unless another field is named — sampled before the job (as many
  as **FK sample**), the way a SQL foreign key samples its parents. A field named like
  `customer_id` or `customerId` holding ObjectIds gets it suggested when the database has a
  `customer`, `customers` or `customeres` collection (*refers to customers*). Top-level fields
  only.

### Supported types

| Engine | Types |
| --- | --- |
| PostgreSQL | smallint/integer/bigint, serial/identity, numeric/real/double/money, boolean, char/varchar/text/citext, uuid, date/time/timetz/timestamp/timestamptz, interval, json/jsonb, inet/cidr, macaddr/macaddr8, bytea, bit/varbit, xml, tsvector, point, int4range/int8range/numrange/tsrange/tstzrange/daterange, arrays of any of these, enums, domains (as their base type, with their CHECK), generated columns, pgvector |
| MySQL | tinyint…bigint (signed and unsigned), decimal/float/double, bit(n), boolean, char/varchar, text types, date/time/datetime(n)/timestamp(n)/year, json, binary/varbinary/blob types, enum, set, point/linestring/polygon/multipoint/geometry (with the column's SRID), vector(n) (MySQL 9.x and Percona Server 9.7), generated and auto-increment columns |

A MySQL `VECTOR(N)` column is filled with `TO_VECTOR('[…]')` values of exactly `N` elements, which
is what a vector index on it (Percona Server 9.7.4-4 or newer) requires. Those values have no plain
text form for `LOAD DATA`, so a bulk fill of such a table inserts its rows instead.

A type with no generator (PostgreSQL box, hstore, multiranges, …) is shown as **unsupported**: left
to the database when it has a default or is nullable, otherwise give it a Constant.

## Fill several tables

The **Several tables** tab (MySQL and PostgreSQL) fills tables you already have in one job.

1. Pick a database, then tick the tables (or **All**).
2. Set **Rows without a parent** (for a table none of whose parents is in the set) and **Rows per
   parent row**, plus seed, workers, batch and on-error.
3. **Plan** lists the tables in the order they will be filled — parents first, from their foreign
   keys — each with its parents and the rows to add: so many per parent row, the largest over its
   parents. Change the ratio of any foreign key, or a table's count, and **Plan again**.
4. **Fill** runs one job, a table at a time, with a progress bar per table.

Each table is filled as on the Existing table tab, with its inferred generators, so foreign keys are
sampled from the parents just filled, self-references become a tree, and composite keys stay
unique. A **cycle** (a department's manager is an employee, an employee's department is a
department) is broken at a nullable key: that column is inserted as NULL, and once both tables are
filled an UPDATE sets it on the new rows to sampled parent keys (this needs a single integer primary
key to find the new rows by). A cycle with no nullable key is refused, naming its constraints; so is
a table that references an empty table left out of the set. Tables that already have rows keep
them; the new rows are added. A table that cannot take more rows — a unique column whose allowed values are
all used, such as one row per priority — is skipped with a warning, and the others are filled.

## Scenarios

The **Scenario** tab creates a database, its tables and their rows in one job.

| Scenario | Tables | Rows at scale 1 |
| --- | --- | --- |
| **Starter** (`starter`) | customers, orders — the sample data set, in `dbcanvas_sample` | 6,000 |
| **Online store** (`ecommerce`) | customers, addresses, categories (a tree), products, product_variants, warehouses, inventory, coupons, carts, cart_items, orders, order_items, payments, shipments, reviews | ~70,000 |
| **HR application** (`hr`) | locations, departments (a tree), job_titles with salary bands, employees (a management tree), emergency_contacts, salaries, job_history, skills, employee_skills, leave_types, leave_requests, leave_balances, performance_reviews, payroll_runs, payslips | ~25,000 |
| **Public library** (`library`) | branches, publishers, genres (a tree), authors, books, book_authors, copies, members, loans, fines, holds | ~114,000 |
| **Blog platform** (`blog`) | users, tags, posts, post_tags, comments (threaded), follows, likes | ~148,000 |
| **Helpdesk** (`helpdesk`) | sla_policies, organizations, users, agents, tags, tickets, ticket_comments, ticket_tags | ~122,000 |
| **Restaurant group** (`restaurant`) | locations, dining_tables, staff, shifts, menu_categories, menu_items, suppliers, ingredients, recipe_items, inventory, reservations, orders, order_items, payments | ~180,000 |
| **Retail bank** (`bank`) | branches, customers, accounts (and the bank's own ledger accounts), cards, merchants, transactions, postings, loans, loan_payments | ~196,000 |
| **Hotel group** (`hotel`) | hotels, room_types, rooms, guests, bookings, payments, housekeeping | ~102,000 |
| **IoT sensors** (`iot`) | sites, devices, sensors, readings (a 15-minute time series over three days), alerts | ~108,000 |
| **School** (`school`) | terms, departments, teachers, courses, sections (a timetable per term), students, enrollments, assignments, grades, attendance (the term in progress) | ~165,000 |
| **Hospital** (`hospital`) | departments, doctors, rooms, diagnoses (ICD-10), medications, lab_tests, patients, appointments (a year back, four weeks ahead), admissions, prescriptions, lab_results, invoices | ~96,000 |
| **Logistics** (`logistics`) | warehouses, carriers, suppliers, products, stock_levels, purchase_orders, po_lines, shipments, shipment_lines, shipment_events (four months) | ~145,000 |
| **Airline** (`airline`) | airports, aircraft_types, aircraft, routes, flights (rotations three weeks back and two ahead), passengers, bookings, tickets, baggage | ~190,000 |

1. Pick a scenario.
2. Set the **database** (default: the scenario's own name), **scale** (0.01 to 1000: it multiplies
   the main entities; reference tables such as categories stay as they are), **seed**, **as of**
   (the data set's "now", default the current time), **workers**, and whether to add **foreign
   keys** and **secondary indexes** (after the load) and **run the checks**. On PostgreSQL,
   **enum columns as PostgreSQL types** makes the enum columns PostgreSQL types (`CREATE TYPE …
   AS ENUM`) instead of the default, a `varchar` with a CHECK. Columns with the same values share
   one type, so they compare with each other as in a hand-made schema (a ticket's priority and its
   SLA policy's are both `en_priority`); a type is `en_<column>` when that is unambiguous, else
   named after the first table that uses it (`en_shipments_status`). The types live in the
   scenario's database, so dropping or recreating it leaves none behind. MySQL has ENUM columns
   either way. The checks and sample queries run the same with or without types.

   Scale 1,000 is 10 million orders or a million employees. The generators keep only what a
   rule needs across rows (`hr`'s management tree is 24 bytes per employee) and write the rest
   as they go: `hr` at scale 1,000 generates 20.7 million rows within about 50 MiB.
3. **Preview** — the DDL (or the MongoDB collections and indexes), the rows per table (exact up to
   scale 1, estimated above it) with five sample rows each, the size on disk, and what is at the
   target database now.
4. **Create and fill**. Progress shows every table. When it is done: the checks, **Open in
   Explorer**, a set of **sample queries** (two of them slow on purpose, for a missing index) that
   open in the Explorer, and **Drop this data set**.

**What the data follows.** Every key, unique constraint and reference holds. An order's subtotal is
the sum of its lines and its grand total adds up; a pending order has no payment; a shipped one has
a shipment; a review comes from a delivered purchase; every customer has exactly one default
address and an order's addresses are its customer's. An employee hierarchy has one root and is at
most eight levels deep; no active employee reports to a leaver; salary periods are contiguous and
inside the band of the title held; approved leave stays within the year's allowance and balances
agree with the requests; payslips add up and follow the salary in force. A library copy is never lent twice at once, its
status says whether it is out, only active members hold a copy now, and every late return has its
fine (0.25 a day, at most 10.00). A blog reply stays on its parent's post and comes after it, and
nobody posts, comments, likes or follows before joining, or follows themselves. A helpdesk ticket's
organization is its requester's, its status matches its timestamps, its first response is its first
agent reply, and its SLA flag is exactly what its priority's policy says. A restaurant table is
never booked twice at once and a party fits it, every order is taken by a server on shift at that
location, and lines, tax (to the cent, at the location's rate), tip, total and payments add up. A
bank transaction's postings sum to zero, every balance is the sum of its postings and each posting
carries the running balance, no checking or savings account goes below zero, a credit account
stays within its limit, and loans are paid down month by month. A hotel room is never booked for
two stays on one night, a party fits its room type, the total is nights × rate, the status follows
the dates, a stay that has ended is paid in full and its room cleaned that day. An IoT device
reports only between its installation and the last time it was seen (and an online one within the
last hour), every reading is inside its sensor's range, and every alert opens on a reading above
its threshold and records the highest reading until the first one back below it. An aircraft
leaves from where it last landed and never flies two flights at once, delays carry through its
rotation, no seat on a flight is sold twice and no cabin has more tickets than seats, no passenger
is on two flights at once, a booking's total is the sum of its fares, cancelled flights and
bookings are refunded and free their seats, and only tickets that flew carry bags. No school teacher, room or student is in two sections
at once, no section has more students than seats, a section is taught by its course's department,
every assignment due has a grade for each student still enrolled, a final score is exactly what
the weighted grades add up to and its letter follows it, attendance falls only on the section's
meeting days before the as-of date (and before a drop), and only students enrolled this term are
active. No hospital doctor or patient is booked twice at once and no bed holds two patients,
appointments follow the doctor's working days and a completed visit has a diagnosis from the
doctor's department, prescriptions and lab results fall inside the visit or stay they belong to,
lab flags follow the test's reference range, and every completed visit and finished stay has an
invoice of the fee (or nights × daily rate) plus 45.00 a lab test, split with the patient's
insurer. A logistics warehouse's stock on hand is exactly its count plus what purchase orders
delivered minus what carriers picked up, never below zero and never less than what pending
shipments hold; an order's status and total follow its lines, and a shipment's status is its
latest tracking event. Customers' orders,
products' sales, books' loans, posts' comments and organizations' tickets follow a long tail.

**Checks.** After a SQL load each scenario runs its checks (10 for the store, 13 for HR, 9 for the
library, 7 for the blog, 6 for the helpdesk, 9 for the restaurant, 7 for the bank, 6 for the
hotel, 5 for IoT, 7 for the airline, 8 for the school, 6 for the hospital, 5 for logistics), each a
query that must return no rows; a failed check makes the job *partial*. On MongoDB the check is one
document per source row in each collection.

**MongoDB shape.** The same rows become documents: child rows are embedded (a customer's addresses,
an order's lines, payments and shipment, an employee's salaries and skills), and fields such as an
order's customer email or a product's category name are copied in. References are ObjectIds,
derived from the row ids, so the same seed and as-of date give the same ids.

**Safety.** A scenario never touches a database it did not make. It creates its database when it
does not exist or is empty. **Drop and recreate** is offered only for a database that carries the
scenario marker (a `_dbcanvas_dataset` table or collection with the scenario, scale, seed and
as-of date), and only after you type its name. **Data sets on this node** lists those databases,
and only those can be dropped from here.

**No server yet.** **Deploy a server for a scenario** (on the connection card, or the empty
state when nothing runs) creates a stack with one database node — Percona Server for MySQL,
Percona Distribution for PostgreSQL or Percona Server for MongoDB, a version (empty: the
latest), a memory limit (default 2 GiB), a name (default `<scenario>-lab`) and an expiry
(default 8 h) — through the normal stack path, waits for it to run (up to an hour: a fresh
node downloads its packages, which on a slow mirror takes most of that), then loads the
scenario on it. It says what it will run before the click, and nothing is deployed without it. The
stack is an ordinary one: **Open the stack** goes to it, it stays if the page is closed (the
load can then be started from the Scenario tab), and it is removed from Stacks, or by its
expiry. The command line does the same with `dbcanvas up NAME --node ps --data ps-01=SCENARIO`.

**Repeating a data set.** The same scenario, scale, seed and as-of date give the same rows.

**Adding rows.** When the database holds a data set of the same scenario, **Add more rows**
loads the scenario again into it at the chosen scale: ids continue from each table's highest,
the rows keep the data set's as-of date, and fixed tables (airports, warehouses, departments…)
are not written again. The foreign keys come off for the load and go back on after it, which
checks every row, old and new; then the checks run over the whole data set. Six scenarios take
more rows this way: `starter`, `ecommerce`, `library`, `iot`, `airline` and `logistics`. The
other eight refuse, with the reason, because their rules span rows a second load cannot see:
a second organization chart (`hr`), the bank's own ledger accounts opened again (`bank`), room
numbers taken twice (`hotel`, `hospital`), slugs, usernames and organization names repeated
(`blog`, `helpdesk`), and shared tables, staff or a timetable double-booked (`restaurant`,
`school`). If adding fails partway, the rows added so far stay and the foreign keys may be off:
recreate the data set.

**Your own scenarios, in YAML alone.** A scenario with no generator of its own is filled from
its YAML: each table's `rows` is a count (× scale, or as it is with `fixed: true`), and each
column says how it is filled. Import one with **Import a scenario (YAML)** on the Scenario tab,
`dbcanvas datagen import FILE`, or `POST /api/datagen/scenarios`; it is checked and
test-generated first, then kept in `~/.dbcanvas/scenarios/` and listed with the others (marked
*yours*). Remove it with **Remove** on its card or `dbcanvas datagen forget NAME`; data sets made
from it stay. It cannot take a built-in scenario's name.

```yaml
apiVersion: dbcanvas/v1
kind: DataScenario
name: tool_lending
title: Tool library
database: tool_lending
tables:
  - name: members
    rows: 800
    columns:
      - {name: id, type: id}
      - {name: full_name, type: string(100), gen: fullname}
      - {name: email, type: string(255), unique: true, gen: template, template: "{full_name|nospace}{id}@{domain}"}
      - {name: card_no, type: string(12), unique: true, gen: pattern, pattern: "TL-[0-9]{9}"}
      - {name: joined_at, type: timestamp, gen: recent, from: -6y}
      - {name: status, type: enum, values: {active: 85, suspended: 5, lapsed: 10}}
  - name: tools
    rows: 150
    columns:
      - {name: id, type: id}
      - {name: name, type: string(80), gen: template, template: "{word} drill"}
      - {name: deposit, type: "decimal(8,2)", gen: range, min: 10, max: 120}
  - name: loans
    rows: 6000
    columns:
      - {name: id, type: id}
      - {name: tool_id, type: ref, ref: tools.id, distribution: zipf}
      - {name: member_id, type: ref, ref: members.id, distribution: zipf}
      - {name: loaned_at, type: timestamp, gen: recent, from: -3y, after: members.joined_at}
      - {name: due_at, type: timestamp, expr: "loaned_at + 7d"}
      - {name: returned_at, type: timestamp, nullable: true, nullPct: 2, expr: "max(loaned_at + 2h, loaned_at + normal(6d, 3d))"}
      - {name: fee, type: "decimal(6,2)", expr: "round(tools.deposit * 0.1, 2)"}
    constraints:
      - noOverlap: {key: tool_id, from: loaned_at, to: returned_at}
mongodb:
  collections:
    - {name: members, from: members}
    - {name: tools, from: tools}
    - {name: loans, from: loans}
```

| Column key | What it does |
| --- | --- |
| `gen` | `fullname`, `firstname`, `lastname` (one person per row), `email`, `company`, `city`, `country`, `phone`, `word`, `sentence`, `paragraph`, `uuid`, `pattern` (with `pattern:`, a regular expression such as `"[A-Z]{3}-[0-9]{4}"`), `template` (with `template:`), `recent` or `between` (times, `from:`/`until:`, weighted to the recent end or even), `range` (numbers, `min:`/`max:`), `bool` (`pct:` true) |
| `template` | text with `{column}`, `{parent.column}`, `{id}`, `{domain}`, `{word}` or `{n}`, each with filters such as `{full_name|slug}` (`slug`, `lower`, `upper`, `nospace`) |
| `from`, `until` | `now`, a date (`2026-01-31`) or an offset from the as-of date (`-8y`, `-90d`, `+2w`, `-6mo`) |
| `after` | a lower bound for a time: an earlier column, or `parent.column` (`members.joined_at`) |
| `expr` | an expression over the row's earlier columns and its parents' columns: `+ - * /`, durations (`21d`, `6h`, `2w`, `1y`), quoted strings, `normal(mean, sd)`, `uniform(a, b)`, `oneof(a, b, …)`, `round(x, n)`, `min(…)`, `max(…)`, `now()`; NULL in gives NULL out. Evaluated in Go, never sent as SQL |
| `values` | for an enum: a list (even odds) or `{value: weight, …}` |
| `nullPct` | the share of NULLs, on a nullable column |
| `distribution` | on a `ref`: `uniform` (default) or `zipf` (a few parents get most rows) |

The `mongodb:` section is optional. Without it the scenario is for MySQL and PostgreSQL only
(`engines:` says so explicitly if you prefer), and a run on MongoDB is refused; with it, every
table must reach MongoDB as a collection (`from:`) or embedded in one (`embed:`), since a table
left out would have rows with nowhere to go.

A column with no `gen` gets a default for its type (a word, a number from 0 to 1,000, a time in
the last year, even odds for a bool). Tables are filled parents first, so a row can read its
parents; a reference to its own table must be nullable, and other cycles are refused. A unique
value that repeats is drawn again, and after 20 tries gets the row's id appended. A table's
`constraints` can hold `noOverlap: {key, from, to}`: rows with the same key never overlap in
time (a NULL `to` is open), and a row that cannot fit is left out, so the count can come out
below `rows`. A value only comes from columns before it; an expression is not capped at the
as-of date unless it says so (`min(…, now())`). MongoDB collections take `denormalize` but not
`embed` (embedding needs a generator that writes a parent and its children together). Checks
and sample queries are optional and work as in the built-in scenarios. In YAML, quote enum values
such as `N`, `Y`, `no` or `off`, which YAML otherwise reads as true or false.

**TimescaleDB.** A scenario table can be a hypertable (`hypertable: {time: column, chunk: 1 day}`
in its YAML; `iot`'s `readings` is one). On PostgreSQL with the `timescaledb` extension
installed and in `shared_preload_libraries`, the run creates the extension and makes the table a
hypertable before the load; elsewhere it stays a plain table and the job's message says so. The
time column must be in every primary and unique key.

**How it works.** A scenario's schema — tables, columns, keys, indexes, MongoDB shape, checks and
sample queries — is a YAML file in `app/catalog/scenarios/`, built into the binary. Its rows come
from Go code (`app/datagen_scn_gen.go`, `datagen_scn_lib.go`, `datagen_scn_blog.go`,
`datagen_scn_helpdesk.go`, `datagen_scn_restaurant.go`, `datagen_scn_bank.go`,
`datagen_scn_hotel.go`, `datagen_scn_iot.go`, `datagen_scn_airline.go`, `datagen_scn_school.go`, `datagen_scn_hospital.go`, `datagen_scn_logistics.go`), one function per scenario, which generates them in one
stream from one random source while several workers write them. Foreign keys and secondary
indexes are added after the load; references that form a cycle (a department's manager) are set
in a pass after it.

## Targets

| Engine | Nodes offered |
| --- | --- |
| PostgreSQL | PostgreSQL, Patroni, repmgr, PostgreSQL Replication, Spock |
| MySQL | Percona Server, PXC, InnoDB Cluster / GR, MySQL Community, MariaDB |
| MongoDB | PSMDB or MDB standalone, replica set members, and the **mongos** router of a sharded cluster |
| Valkey | standalone Valkey nodes (keys, below) |

Also offered:

- **All-in-One** database instances, listed per instance.
- **Databases deployed by an operator in a K3D frame**:
  - PostgreSQL — the primary only, whether or not its Service has an outside address.
  - MongoDB — members and mongos routers with a LoadBalancer or NodePort Service (not config
    servers).
  - MySQL — the HAProxy, ProxySQL or Router Service of a cluster with an outside address
    (LoadBalancer or NodePort), dialled like a proxy endpoint (below); replica tiers are not
    offered.

- **Proxy endpoints that take writes** — ProxySQL, HAProxy's write port, PgBouncer, MySQL
  Router's read-write port — listed as *proxy → what it fronts*, so the rows go through the
  routing an application would use. The Data Generator dials them over the stack network with the
  Go drivers and the account the [Database Explorer](DATABASE_EXPLORER.md) uses for them, instead
  of running the database's own client in its container; bulk loads (COPY, LOAD DATA) are off
  there, since they need the server's container. Read-only ports are not offered.

Nodes that run as [virtual machines](VM_NODES.md) work like container nodes.

**How rows reach a node.** A MySQL or PostgreSQL node is dialled the same way: Go drivers over the
stack network, with the Explorer's account (MySQL `admin`, the PostgreSQL superuser), so each
batch is a statement on an open session instead of a client started in the container. When the
node cannot be dialled — no address on the stack network, the account refused — the database's
own client in its container is used instead, as it is for MongoDB, All-in-One instances,
PostgreSQL in K3D, and the bulk loads (COPY, LOAD DATA), which read a file in the server's
container.

Write to the primary. Any PXC or Galera member accepts writes; on async replication, Group
Replication (InnoDB Cluster), Patroni or a MongoDB replica set, pick the primary — or a proxy
that sends writes to it (MySQL Router's read/write port, HAProxy's write port, ProxySQL,
PgBouncer). The connection list asks each member whether it takes writes now
(`pg_is_in_recovery()`, `read_only`/`super_read_only`, MongoDB `hello`), so a member that refuses
them is listed as *replica, refuses writes* even after a failover moved the primary. A job aimed at
one is refused before anything is created, naming the Group Replication primary where there is
one ("myidc02 refuses writes right now (it is a replica): its group's primary is myidc01"). Writing
rows to a file needs only the table's shape, so a replica can be its source.

### Valkey

A standalone Valkey node gets a form of its own instead of tables: a **key pattern** (`{n}` a
sequence from 1, `{uuid}`, `{word}`, `{int}`: `user:{n}`, `session:{uuid}`), how many **keys**,
a **type** — string, hash, list, set or sorted set — and its values from the generators word,
sentence, paragraph, firstname, lastname, fullname, email, city, int, decimal, uuid, json,
timestamp, bool and bytes (a hash takes `name:generator` fields; a list, set or sorted set
a number of members between two bounds, and a sorted set scores in a range), an optional
**TTL** between two bounds in seconds, the logical database (0–15) and a seed. **Preview**
shows the first keys' commands and how many keys the database holds. Keys are pipelined over
several connections, 500 per round trip; a collection key is deleted before it is written, so
its members are exactly the generated ones, and a key the pattern repeats is overwritten. API:
`POST …/valkey/preview` and `POST …/valkey` with `{"keyPattern", "count", "type", "value",
"fields": [{"name", "gen"}], "minLen", "maxLen", "scoreMin", "scoreMax", "ttlMin", "ttlMax",
"db", "seed", "batch", "threads"}`. A Valkey cluster is not a target (its keys live on
other shards).

## API

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/datagen/connections` | Nodes you can generate into |
| GET | `/api/datagen/stacks/{id}/nodes/{nid}/databases` | Databases on a node |
| GET | `/api/datagen/stacks/{id}/nodes/{nid}/tables?db=` | Tables or collections, with row counts |
| GET | `/api/datagen/stacks/{id}/nodes/{nid}/columns?db=&schema=&table=` | Column template: types, keys, checks, inferred generators, warnings |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/preview` | Sample rows (no writes); `?rows=` up to 100 |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/test-insert` | Insert 20 rows and roll them back |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/generate` | Start a job; returns `{jobId, warnings}` |
| GET | `/api/datagen/jobs` | Running and recent jobs; `?stackId=` |
| GET | `/api/datagen/jobs/{job}` | Job progress |
| POST | `/api/datagen/jobs/{job}/cancel` | Cancel a job |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/sample-schema` | Create and fill `dbcanvas_sample` (starter); nothing changes when it exists |
| GET | `/api/datagen/scenarios` | Scenarios, with tables and row counts at scale 1 |
| GET | `/api/datagen/scenarios/{name}?engine=` | One scenario, with its DDL |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/scenario/preview` | What a run would create; writes nothing |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/scenario` | Create and fill; returns `{jobId}` |
| GET | `/api/datagen/stacks/{id}/nodes/{nid}/datasets` | Data sets a scenario made on the node |
| DELETE | `/api/datagen/stacks/{id}/nodes/{nid}/datasets/{db}?confirm={db}` | Drop one |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/generate-set/plan` | Several tables: order, counts, cycles; writes nothing |
| POST | `/api/datagen/stacks/{id}/nodes/{nid}/generate-set` | Fill several tables in one job; returns `{jobId, plan}` |
| GET | `/api/datagen/templates?engine=&signature=` | Saved templates (those for a table's shape with both) |
| POST | `/api/datagen/templates` | Save a template (JSON), or import one (`Content-Type: application/yaml`) |
| GET | `/api/datagen/templates/{tid}` | One template; `?format=yaml` downloads it |
| DELETE | `/api/datagen/templates/{tid}` | Delete a template |

Preview, test insert and generate take the same body (preview takes `?rows=` up to 100, default 10):

```jsonc
{
  "database": "appdb", "schema": "public", "table": "users",
  "rows": 1000000, "batch": 2000, "threads": 8,
  "seed": 42,                 // 0 = random
  "asOf": "2026-12-01",       // optional: the "now" dates are generated relative to
  "stopOnError": true,
  "fkSampleSize": 1000,
  "columns": [
    { "name": "id",         "generator": "default" },
    { "name": "org_id",     "generator": "fk",       "options": { "dist": "exactly", "per": 3 } },  // or zipf, perParent with perMin/perMax
    { "name": "manager_id", "generator": "self_tree", "options": { "rootPct": 5, "depth": 4, "fanOut": 8 } },
    { "name": "total",      "generator": "expr",     "options": { "expr": "quantity * price" } },
    { "name": "label",      "generator": "copy",     "options": { "from": "sku" } },
    { "name": "email",      "generator": "email",    "options": { "nullPct": 5 } },
    { "name": "age",        "generator": "randint",  "options": { "min": 18, "max": 90 } },
    { "name": "tier",       "generator": "weighted", "options": { "values": "gold:1, silver:3, bronze:6" } },
    { "name": "sku",        "generator": "pattern",  "options": { "pattern": "[A-Z]{3}-[0-9]{5}" } },
    { "name": "embedding",  "generator": "pgvector", "options": { "dim": 1536, "min": -1, "max": 1 } },
    { "name": "full_label", "skip": true }
  ],
  // optional run modes
  "mode": "size",              // "" (a row count) | "size" | "trickle"
  "targetBytes": 5368709120,   // with "size"
  "rateLimit": 2000,           // rows per second; required with "trickle"
  "truncate": true, "truncateConfirm": "users",  // empty the table first: repeat its name
  "churnUpdatePct": 10, "churnDeletePct": 5,     // then update and delete these shares (rows 0: only that)
  "bulk": "auto",                                // COPY / LOAD DATA from 50,000 rows; "on" or "off"
  "output": "csv"                                // or "sql", "ndjson": write a file instead of the table
}
```

Several tables take:

```jsonc
{
  "database": "appdb",
  "tables": [{ "schema": "public", "table": "orders", "rows": 0 }, { "table": "customers", "rows": 2000 }],
  // or "all": true (with "schema" to keep to one); "rows": 0 means proposed from the ratios
  "baseRows": 1000,            // a table with no parent in the set
  "ratio": 5,                  // rows per parent row…
  "ratios": { "public.orders.orders_customer_id_fkey": 12 },   // …or per foreign key
  "seed": 42, "threads": 4, "batch": 1000, "stopOnError": true
}
```

A scenario run takes:

```jsonc
{
  "scenario": "ecommerce", "database": "shop", "scale": 5, "seed": 42, "asOf": "2026-12-01",
  "mode": "create",            // or "recreate", with "confirm": "<database>"; or "append" to add rows
  "foreignKeys": true, "indexes": true, "verify": true, "batch": 1000, "threads": 4,
  "enumTypes": false            // PostgreSQL: enum columns as CREATE TYPE … AS ENUM
}
```

A job snapshot looks like:

```jsonc
{ "id": "…", "kind": "table",          // table | set | scenario
  "status": "running",                 // running | done | partial | error | canceled | interrupted
  "stackId": 59, "stackName": "DB Servers", "nodeId": "…", "nodeLabel": "ps-01", "engine": "mysql",
  "database": "appdb", "schema": "appdb", "table": "users",   // a scenario: its name
  "total": 1000000, "inserted": 734000, "errors": 0,
  "errorList": [{ "message": "…", "column": "…", "rows": 1000 }],
  "warnings": [], "phase": "inserting",
  "rowsPerSec": 48211.5, "elapsedSec": 15.2, "etaSec": 5.5, "message": "", "seed": 42,
  "tables": [{ "name": "orders", "status": "running", "total": 10000, "inserted": 4000, "errors": 0 }],
  "checks": [{ "name": "…", "passed": true, "rows": 0 }],
  "mode": "size", "targetBytes": 5368709120, "bytes": 2147483648,   // run modes only
  "updated": 500, "deleted": 250 }                                    // churn only
```

## Command line

`dbcanvas datagen` does the same over the service's API, for scripts and for the `dbcanvas` skill.
STACK is a stack's name or id, NODE a node's label (ps-01) or id.

```text
dbcanvas datagen scenarios [--json]
dbcanvas datagen run   STACK NODE --scenario NAME [--db NAME] [--scale N] [--seed N] [--as-of DATE]
                       [--recreate | --add] [--no-fks] [--no-indexes] [--no-checks] [--enum-types]
                       [--wait] [--json]
dbcanvas datagen fill  STACK NODE DB.TABLE [--rows N] [--template FILE] [--seed N] [--workers N]
                       [--rate N] [--until-size 5GiB | --trickle] [--truncate]
                       [--churn-update PCT] [--churn-delete PCT] [--churn-only] [--bulk auto|on|off]
                       [--wait] [--json]
dbcanvas datagen jobs  [STACK] [--json]
dbcanvas datagen drop  STACK NODE DB [--yes]
dbcanvas datagen import FILE [--replace]     # a scenario defined in YAML alone
dbcanvas datagen forget NAME                 # remove one you imported
```

Without `--wait` a command prints the job's id and returns. With it, it shows progress on standard
error and exits 1 when the job did not end *done* (a failed row, a failed check). `fill` takes the
table as `DB.TABLE`, or `DB.SCHEMA.TABLE` on PostgreSQL; `--template` is a file exported from the
page. `drop` asks you to type the database's name unless `--yes`, and the server drops only a
database a scenario made.

```sh
dbcanvas datagen run lab ps-01 --scenario library --scale 5 --seed 42 --wait
dbcanvas datagen fill lab pg-01 appdb.public.events --until-size 2GiB --workers 8 --wait
dbcanvas datagen fill lab ps-01 appdb.orders --trickle --rate 50      # until: dbcanvas datagen jobs, then cancel
```

A lab can also arrive loaded: `dbcanvas up` takes `--data NODE=SCENARIO[:scale=N,seed=N,db=NAME,asOf=DATE,enumTypes=true]`
(or a stack file's `data:` list), deploys, waits for the nodes, and then creates and fills each
data set. See [the `dbcanvas` command](CLI.md#dbcanvas-up).

