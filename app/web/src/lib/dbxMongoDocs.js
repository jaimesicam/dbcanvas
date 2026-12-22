// What the names the MongoDB editor completes mean, a line each, for the list and the hover: the
// server has no help of its own to ask.
const read = (s) => Object.fromEntries(s.trim().split('\n').map((l) => { const i = l.indexOf(' '); return [l.slice(0, i), l.slice(i + 1).trim()] }))

export const STAGE_DOCS = read(`
$match Keeps the documents that fit a filter. First in a pipeline it can use an index.
$group One document for each value of _id, with accumulators such as $sum and $avg.
$project Which fields go on, and new ones worked out from them.
$sort Orders the documents. Without an index it may need memory for all of them.
$limit Lets only the first documents through.
$skip Passes over the first documents.
$unwind One document for each element of an array.
$lookup Adds the matching documents of another collection, as an array.
$addFields Adds fields, or replaces them. The others stay.
$set Adds fields, or replaces them. The others stay.
$unset Removes fields.
$count One document with the number of documents that came in.
$facet Several pipelines over the same documents, side by side.
$bucket Groups the documents into ranges with the borders you give.
$bucketAuto Groups the documents into a number of ranges of about the same size.
$sortByCount Counts the documents by a value, most first.
$replaceRoot Puts an embedded document in the place of the whole one.
$replaceWith Puts an embedded document in the place of the whole one.
$sample Takes documents at random.
$graphLookup Follows references from document to document, to any depth.
$unionWith Adds the documents of another collection after these.
$setWindowFields Works out values over a window of neighbouring documents, such as running totals.
$densify Adds documents where values in a series are missing.
$fill Fills in null and missing fields.
$geoNear Orders the documents by their distance from a point. It has to be the first stage.
$indexStats How often each index of the collection was used since the server started.
$collStats Size and latency figures of the collection.
$currentOp The operations running on the server. Run it on the admin database.
$out Writes the result to a collection, in place of what is there.
$merge Writes the result into a collection, joined to what is there.
`)

export const OPERATOR_DOCS = read(`
$eq Equal to the value.
$ne Not equal to the value. Documents without the field fit too.
$gt Greater than the value.
$gte Greater than the value, or equal to it.
$lt Less than the value.
$lte Less than the value, or equal to it.
$in Any of the values in the list.
$nin None of the values in the list. Documents without the field fit too.
$and Every one of the conditions.
$or At least one of the conditions.
$nor None of the conditions.
$not The opposite of the condition. Documents without the field fit too.
$exists Whether the document has the field.
$type The field has this type, such as "string" or "date".
$expr Compares with an expression, for example two fields of one document.
$regex Text that fits a regular expression. Only a pattern that starts with ^ uses an index well.
$options Options for $regex: i ignores case, m reads lines, x allows blanks, s lets a dot match a line end.
$elemMatch One element of the array fits all the conditions.
$all The array has every one of these values.
$size The array has this many elements. In an expression: how many elements it has.
$mod The number divided by one value leaves the other.
$jsonSchema The document fits a JSON schema.
$text Searches the text index of the collection.
$search The words for $text to look for.
$where A JavaScript condition. It runs for every document, so it is slow.
$set Sets the value of a field.
$unset Removes the field.
$inc Adds a number to the field.
$mul Multiplies the field by a number.
$rename Gives the field another name.
$setOnInsert Sets fields only when an upsert inserts the document.
$min The smallest value. In an update: replaces the field if the new value is smaller.
$max The largest value. In an update: replaces the field if the new value is larger.
$currentDate Sets the field to the server's date.
$push Adds an element to an array. In $group: an array of all the values.
$addToSet Adds an element to an array unless it is there. In $group: an array of the different values.
$pull Removes the elements that fit from an array.
$pop Removes the first or the last element of an array.
$each Several elements for $push or $addToSet.
$position Where in the array $push puts the elements.
$slice Part of an array.
$bit Changes the bits of a whole number.
$sum Adds the values up. { $sum: 1 } counts documents.
$avg The average of the values.
$first The first value of the group, or the first element of an array.
$last The last value of the group, or the last element of an array.
$stdDevPop The standard deviation of all the values.
$stdDevSamp The standard deviation, taking the values as a sample.
$cond One value if a condition holds and another if not.
$ifNull The first value that is not null or missing.
$switch The value of the first case that holds.
$add Adds numbers, or milliseconds to a date.
$subtract One number less another, or the milliseconds between two dates.
$multiply Multiplies numbers.
$divide One number divided by another.
$round Rounds to a number of decimals.
$abs The number without its sign.
$ceil Rounds up.
$floor Rounds down.
$concat Joins texts. One that is null makes the result null.
$substrCP Part of a text, by characters.
$toLower The text in small letters.
$toUpper The text in capitals.
$trim The text without the blanks around it.
$split The parts of a text, as an array.
$strLenCP How many characters a text has.
$arrayElemAt The element at a position, from 0. A negative one counts from the end.
$filter The elements of an array that fit.
$map An expression worked out for each element of an array.
$reduce Works through an array to one value.
$concatArrays Joins arrays.
$isArray Whether the value is an array.
$dateToString A date as text, in a format you give.
$dateTrunc A date cut to its hour, day, week or month.
$dateDiff How many units of time lie between two dates.
$dateAdd A date with an amount of time added.
$year The year of a date.
$month The month of a date, 1 to 12.
$dayOfMonth The day of the month of a date.
$hour The hour of a date, in UTC unless a timezone is given.
$toInt The value as a 32-bit whole number.
$toLong The value as a 64-bit whole number.
$toDouble The value as a floating-point number.
$toString The value as text.
$toDate The value as a date.
$toObjectId The text as an ObjectId.
$mergeObjects Several documents as one. A later field replaces an earlier one.
$objectToArray A document as an array of its names and values.
$arrayToObject An array of names and values as a document.
`)

export const METHOD_DOCS = read(`
find (filter, projection) The documents that fit a filter.
findOne (filter, projection) The first document that fits.
aggregate ([stages]) Runs a pipeline of stages.
countDocuments (filter) Counts the documents that fit, by reading them or an index.
estimatedDocumentCount () The number of documents from the collection's metadata. It can be off after a crash or on a sharded cluster.
distinct (field, filter) The different values of a field.
insertOne (document) Adds a document.
insertMany ([documents]) Adds several documents.
updateOne (filter, update, options) Changes the first document that fits.
updateMany (filter, update, options) Changes every document that fits.
replaceOne (filter, document, options) Puts another document in the place of the first that fits.
deleteOne (filter) Deletes the first document that fits.
deleteMany (filter) Deletes every document that fits.
findOneAndUpdate (filter, update, options) Changes the first document that fits and returns it.
findOneAndReplace (filter, document, options) Replaces the first document that fits and returns it.
findOneAndDelete (filter, options) Deletes the first document that fits and returns it.
getIndexes () The indexes of the collection.
createIndex (keys, options) Builds an index: { field: 1 }, or -1 for descending.
dropIndex (name) Drops an index.
hideIndex (name) Keeps an index but stops queries from using it.
unhideIndex (name) Lets queries use a hidden index again.
stats () Size, documents and indexes of the collection. On a database: of all its collections.
validate (options) Checks the collection and its indexes. It holds a lock while it does.
drop () Drops the collection with its indexes.
explain (verbosity) The plan, instead of the result.
sort ({field: 1}) The order of the result. -1 is descending.
limit (n) At most this many documents.
skip (n) Passes over the first documents. It still reads them.
projection ({field: 1}) Which fields to return.
hint (index) Makes the query use this index.
collation ({locale}) The language rules for comparing text.
maxTimeMS (ms) The server ends the query after this long.
allowDiskUse (true) Lets a large sort write to disk.
count () How many documents fit.
toArray () All the documents, as an array.
getCollection (name) A collection by its name, for a name that is not a plain word.
getSiblingDB (name) Another database on the same connection.
runCommand ({command: 1}) Runs a database command.
adminCommand ({command: 1}) Runs a command on the admin database.
getCollectionNames () The names of the collections.
getCollectionInfos () The collections, with their options.
createCollection (name, options) Creates a collection, for example a capped or a time series one.
createView (name, source, pipeline) A named pipeline over a collection, read like a collection.
serverStatus () The server's counters since it started.
hello () Which member this is, and who the primary is.
currentOp () The operations running now.
killOp (opid) Ends an operation.
getProfilingStatus () Whether slow operations are recorded, and from how slow.
setProfilingLevel (level, slowms) 0 stops recording, 1 records slow operations, 2 all of them.
version () The server's version.
dropDatabase () Drops the database with everything in it.
`)
